// Package github offers the open issues and pull requests of a GitHub Project, and follows them,
// so closing one finishes its task in whatnow.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jameynakama/whatnow/internal/integrations"
)

const defaultEndpoint = "https://api.github.com/graphql"

// A page holds at most 100 items, the most one request returns, and a pull reads at most three.
const maxPages = 3

// itemFields is what one item of the board shows: its fields, and the issue, pull request, or
// draft it holds.
const itemFields = `id isArchived
	fieldValues(first: 30) {nodes{__typename
		... on ProjectV2ItemFieldTextValue {text field {... on ProjectV2FieldCommon {name}}}
		... on ProjectV2ItemFieldSingleSelectValue {name field {... on ProjectV2FieldCommon {name}}}}}
	content {__typename
		... on Issue {number title body state url repository{nameWithOwner}}
		... on PullRequest {number title body state url repository{nameWithOwner}}
		... on DraftIssue {id}}`

// A project belongs to a user or to an organization, and its address says which.
const (
	userQuery         = `query($login: String!, $number: Int!, $cursor: String) {user(login: $login) {projectV2(number: $number) {%s}}}`
	organizationQuery = `query($login: String!, $number: Int!, $cursor: String) {organization(login: $login) {projectV2(number: $number) {%s}}}`
	projectFields     = `title url closed items(first: 100, after: $cursor) {totalCount pageInfo{hasNextPage endCursor} nodes{%s}}`
)

var (
	errBadAddress    = errors.New("that isn't a GitHub project's address")
	errUnreachable   = errors.New("Can't reach GitHub")
	errRejected      = errors.New("GitHub rejected the token")
	errUnreadable    = errors.New("couldn't read GitHub's answer")
	errNoProject     = errors.New("GitHub can't find that project, or the token can't see it")
	errClosedProject = errors.New("that project is closed")
)

// GitHub is the GitHub integration.
type GitHub struct {
	client   *http.Client
	endpoint string
}

// NewAt returns the integration at endpoint, blank for GitHub, or a fake in a test. A nil client
// means one that gives up after 30 seconds.
func NewAt(client *http.Client, endpoint string) *GitHub {
	if endpoint == "" {
		endpoint = defaultEndpoint
	}
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &GitHub{client: client, endpoint: endpoint}
}

func (*GitHub) ID() string                { return "github" }
func (*GitHub) Name() string              { return "GitHub" }
func (*GitHub) Pulls() integrations.Pulls { return integrations.PullsTickets }

func (*GitHub) Fields() []integrations.Field {
	return []integrations.Field{
		{Key: "project", Label: "Project", Kind: integrations.Text, Required: true, Help: "Your project's address, such as https://github.com/users/octocat/projects/3"},
		{Key: "token", Label: "Access token", Kind: integrations.Secret, Required: true, Help: "In GitHub: Settings → Developer settings → Personal access tokens, with read access to projects and to the board's repositories"},
	}
}

var projectPath = regexp.MustCompile(`^/(users|orgs)/([^/]+)/projects/([0-9]+)(?:/(?:views|insights)/[0-9]+)?/?$`)

// project is the project an address names.
type project struct {
	login        string
	organization bool
	number       int
}

// projectAt reads a project's address, such as https://github.com/users/octocat/projects/3/views/1.
func projectAt(address string) (project, bool) {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return project{}, false
	}
	parts := projectPath.FindStringSubmatch(u.Path)
	if parts == nil {
		return project{}, false
	}
	number, _ := strconv.Atoi(parts[3])
	return project{login: parts[2], organization: parts[1] == "orgs", number: number}, true
}

// Pull offers the project's open issues and pull requests. The window is ignored: a ticket isn't
// for a day.
func (g *GitHub) Pull(ctx context.Context, cfg integrations.Config, _, _ time.Time) []integrations.Source {
	src := integrations.Source{Label: "GitHub"}
	p, ok := projectAt(cfg.Values["project"])
	if !ok {
		src.Err = errBadAddress
		return []integrations.Source{src}
	}
	tickets, title, more, err := g.items(ctx, p, cfg.Values["token"])
	src.Tickets, src.More, src.Err = tickets, more, err
	if title != "" {
		src.Label = title
	}
	return []integrations.Source{src}
}

// item is one card of the board.
type item struct {
	Archived bool `json:"isArchived"`
	// Values are the board's fields, in its order.
	FieldValues struct {
		Nodes []fieldValue `json:"nodes"`
	} `json:"fieldValues"`
	Content struct {
		Kind       string  `json:"__typename"`
		Number     int     `json:"number"`
		Title      string  `json:"title"`
		Body       *string `json:"body"`
		State      string  `json:"state"`
		URL        string  `json:"url"`
		Repository struct {
			NameWithOwner string `json:"nameWithOwner"`
		} `json:"repository"`
	} `json:"content"`
}

type fieldValue struct {
	Kind  string `json:"__typename"`
	Text  string `json:"text"`
	Name  string `json:"name"`
	Field struct {
		Name string `json:"name"`
	} `json:"field"`
}

// page is one page of a project's items.
type page struct {
	Title  string `json:"title"`
	Closed bool   `json:"closed"`
	Items  struct {
		TotalCount int `json:"totalCount"`
		PageInfo   struct {
			HasNextPage bool   `json:"hasNextPage"`
			EndCursor   string `json:"endCursor"`
		} `json:"pageInfo"`
		Nodes []item `json:"nodes"`
	} `json:"items"`
}

// request is one GraphQL request.
type request struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

// graphErr is one error GraphQL reports on a 200, alongside whatever data it could still give.
type graphErr struct {
	Message string `json:"message"`
	Type    string `json:"type"`
}

// items returns the project's open tickets in the board's order, its title, and how many more
// items lie past the pages read. Its errors never wrap the client's, and never hold the token.
func (g *GitHub) items(ctx context.Context, p project, token string) ([]integrations.Ticket, string, int, error) {
	owner, query := "user", fmt.Sprintf(userQuery, fmt.Sprintf(projectFields, itemFields))
	if p.organization {
		owner, query = "organization", fmt.Sprintf(organizationQuery, fmt.Sprintf(projectFields, itemFields))
	}
	vars := map[string]any{"login": p.login, "number": p.number}
	tickets, title, seen, total := []integrations.Ticket{}, "", 0, 0
	for range maxPages {
		body, err := g.post(ctx, token, request{Query: query, Variables: vars})
		if err != nil {
			return nil, "", 0, err
		}
		var a struct {
			Errors []graphErr `json:"errors"`
			Data   map[string]struct {
				ProjectV2 *page `json:"projectV2"`
			} `json:"data"`
		}
		if json.Unmarshal(body, &a) != nil {
			return nil, "", 0, errUnreadable
		}
		if err := graphqlErrs(a.Errors, errNoProject); err != nil {
			return nil, "", 0, err
		}
		pg := a.Data[owner].ProjectV2
		if pg == nil {
			return nil, "", 0, errUnreadable
		}
		if pg.Closed {
			return nil, "", 0, errClosedProject
		}
		title, total = pg.Title, pg.Items.TotalCount
		for _, it := range pg.Items.Nodes {
			seen++
			tk, ok, err := ticket(it)
			if err != nil {
				return nil, "", 0, err
			}
			if ok {
				tickets = append(tickets, tk)
			}
		}
		if !pg.Items.PageInfo.HasNextPage {
			break
		}
		vars["cursor"] = pg.Items.PageInfo.EndCursor
	}
	return tickets, title, max(total, seen) - seen, nil
}

// ticket reads one board item. It's false for anything that isn't an open issue or pull request
// the board hasn't marked Done, such as a draft.
func ticket(it item) (integrations.Ticket, bool, error) {
	c := it.Content
	if it.Archived || (c.Kind != "Issue" && c.Kind != "PullRequest") || c.State != "OPEN" || done(it.FieldValues.Nodes) {
		return integrations.Ticket{}, false, nil
	}
	if c.Number <= 0 || c.Repository.NameWithOwner == "" || c.Title == "" {
		return integrations.Ticket{}, false, errUnreadable
	}
	number := "#" + strconv.Itoa(c.Number)
	_, name, _ := strings.Cut(c.Repository.NameWithOwner, "/")
	return integrations.Ticket{
		Key: c.Repository.NameWithOwner + number, Title: name + number + " " + c.Title,
		Notes: notes(it.FieldValues.Nodes, c.Body), URL: c.URL,
	}, true, nil
}

// done says whether the board's Status says the item is done.
func done(values []fieldValue) bool {
	for _, v := range values {
		if v.Kind == "ProjectV2ItemFieldSingleSelectValue" && v.Field.Name == "Status" && strings.EqualFold(v.Name, "done") {
			return true
		}
	}
	return false
}

// notes reads the board's select and text fields, Title left out, as one line, then the item's
// body, such as "Status: Planned · Portfolio ID: morning\n\n## Details".
func notes(values []fieldValue, body *string) string {
	var parts []string
	for _, v := range values {
		value := ""
		switch v.Kind {
		case "ProjectV2ItemFieldSingleSelectValue":
			value = v.Name
		case "ProjectV2ItemFieldTextValue":
			value = v.Text
		}
		if v.Field.Name != "" && v.Field.Name != "Title" && value != "" {
			parts = append(parts, v.Field.Name+": "+value)
		}
	}
	line := strings.Join(parts, " · ")
	if body == nil || *body == "" {
		return line
	}
	if line == "" {
		return *body
	}
	return line + "\n\n" + *body
}

// graphqlErrs turns GraphQL's errors into one for the user. notFound is what a NOT_FOUND means to
// the caller: the project it asked for by address, or nothing when a ticket it asked about is
// gone. A rejected token is reported before anything else.
func graphqlErrs(errs []graphErr, notFound error) error {
	var msgs []string
	for _, e := range errs {
		switch e.Type {
		case "FORBIDDEN", "UNAUTHORIZED", "INSUFFICIENT_SCOPES":
			return errRejected
		case "NOT_FOUND":
			if notFound != nil {
				return notFound
			}
		default:
			msgs = append(msgs, e.Message)
		}
	}
	if len(msgs) > 0 {
		return errors.New(strings.Join(msgs, " "))
	}
	return nil
}

// post sends one GraphQL request and returns GitHub's answer. Its errors never wrap the client's,
// and never hold the token.
func (g *GitHub) post(ctx context.Context, token string, req request) ([]byte, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, errUnreadable
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, g.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errUnreachable
	}
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := g.client.Do(httpReq)
	if err != nil {
		return nil, errUnreachable
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, errRejected
	default:
		return nil, fmt.Errorf("GitHub answered %d", resp.StatusCode)
	}
	body, err = io.ReadAll(resp.Body)
	if err != nil {
		return nil, errUnreachable
	}
	return body, nil
}
