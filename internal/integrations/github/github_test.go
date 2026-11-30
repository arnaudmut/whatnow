package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jameynakama/whatnow/internal/domain"
	"github.com/jameynakama/whatnow/internal/integrations"
)

const (
	testToken   = "github-test-token"
	testProject = "https://github.com/users/me/projects/8"
)

// board is one page of a project, as GitHub gives it: an open issue with the fields a board adds,
// an open pull request, then what a pull leaves out.
const board = `{"data":{"user":{"projectV2":{"title":"Homelab Portfolio","url":"https://github.com/users/me/projects/8","closed":false,"items":{"totalCount":6,"pageInfo":{"hasNextPage":false,"endCursor":"c6"},"nodes":[
	{"id":"i1","type":"ISSUE","isArchived":false,
	 "fieldValues":{"totalCount":7,"nodes":[{"__typename":"ProjectV2ItemFieldRepositoryValue"},{"__typename":"ProjectV2ItemFieldTextValue","text":"Pick issues","field":{"name":"Title"}},{"__typename":"ProjectV2ItemFieldSingleSelectValue","name":"Planned","field":{"name":"Status"}},{"__typename":"ProjectV2ItemFieldTextValue","text":"morning","field":{"name":"Portfolio ID"}}]},
	 "content":{"__typename":"Issue","number":26,"title":"Pick issues","body":"## Details\n- Keep the Markdown","state":"OPEN","url":"https://github.com/me/whatnow/issues/26","repository":{"nameWithOwner":"me/whatnow"}}},
	{"id":"i2","type":"PULL_REQUEST","isArchived":false,
	 "fieldValues":{"totalCount":5,"nodes":[{"__typename":"ProjectV2ItemFieldTextValue","text":"Update a dependency","field":{"name":"Title"}},{"__typename":"ProjectV2ItemFieldSingleSelectValue","name":"Blocked","field":{"name":"Status"}}]},
	 "content":{"__typename":"PullRequest","number":40,"title":"Update a dependency","body":"Renovate opened it.","state":"OPEN","url":"https://github.com/me/workspace/pull/40","repository":{"nameWithOwner":"me/workspace"}}},
	{"id":"i3","type":"ISSUE","isArchived":false,"fieldValues":{"totalCount":1,"nodes":[{"__typename":"ProjectV2ItemFieldTextValue","text":"Closed","field":{"name":"Title"}}]},"content":{"__typename":"Issue","number":3,"title":"Closed","body":null,"state":"CLOSED","url":"https://github.com/me/whatnow/issues/3","repository":{"nameWithOwner":"me/whatnow"}}},
	{"id":"i4","type":"ISSUE","isArchived":false,"fieldValues":{"totalCount":2,"nodes":[{"__typename":"ProjectV2ItemFieldTextValue","text":"Ticked off","field":{"name":"Title"}},{"__typename":"ProjectV2ItemFieldSingleSelectValue","name":"Done","field":{"name":"Status"}}]},"content":{"__typename":"Issue","number":4,"title":"Ticked off","body":null,"state":"OPEN","url":"https://github.com/me/whatnow/issues/4","repository":{"nameWithOwner":"me/whatnow"}}},
	{"id":"i5","type":"DRAFT_ISSUE","isArchived":false,"fieldValues":{"totalCount":1,"nodes":[{"__typename":"ProjectV2ItemFieldTextValue","text":"An outcome","field":{"name":"Title"}}]},"content":{"__typename":"DraftIssue","id":"d5"}},
	{"id":"i6","type":"ISSUE","isArchived":true,"fieldValues":{"totalCount":1,"nodes":[{"__typename":"ProjectV2ItemFieldTextValue","text":"Archived","field":{"name":"Title"}}]},"content":{"__typename":"Issue","number":6,"title":"Archived","body":null,"state":"OPEN","url":"https://github.com/me/whatnow/issues/6","repository":{"nameWithOwner":"me/whatnow"}}}
]}}}}}`

// pull runs one pull against the fake at address and returns its source. No pull error may hold the token.
// pull runs one pull against the fake at address and returns its source. No pull error may hold
// the token.
func pull(t *testing.T, client *http.Client, address string) integrations.Source {
	t.Helper()
	return pullWith(t, client, address, integrations.Config{Values: map[string]string{"project": testProject, "token": testToken}})
}

// pullWith is pull with the integration's settings given.
func pullWith(t *testing.T, client *http.Client, address string, cfg integrations.Config) integrations.Source {
	t.Helper()
	sources := NewAt(client, address).Pull(context.Background(), cfg, time.Time{}, time.Time{})
	if len(sources) != 1 {
		t.Fatalf("got %d sources, want 1", len(sources))
	}
	if err := sources[0].Err; err != nil && strings.Contains(err.Error(), testToken) {
		t.Fatal("pull error contains the token")
	}
	return sources[0]
}

func TestPullOffersAProjectsOpenIssuesAndPullRequestsInBoardOrder(t *testing.T) {
	asked := make(chan request, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			t.Error("missing or incorrect token authorization")
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("request body: %v", err)
		}
		select {
		case asked <- req:
		default:
			t.Error("made more than one request")
		}
		fmt.Fprint(w, board)
	}))
	defer srv.Close()

	src := pull(t, nil, srv.URL)
	if src.Err != nil || src.Label != "Homelab Portfolio" || src.More != 0 {
		t.Fatalf("source = %+v, want the project's title, no more and no error", src)
	}
	want := []integrations.Ticket{
		{Key: "me/whatnow#26", Title: "whatnow#26 Pick issues", Notes: "Status: Planned · Portfolio ID: morning\n\n## Details\n- Keep the Markdown", URL: "https://github.com/me/whatnow/issues/26"},
		{Key: "me/workspace#40", Title: "workspace#40 Update a dependency", Notes: "Status: Blocked\n\nRenovate opened it.", URL: "https://github.com/me/workspace/pull/40"},
	}
	if !reflect.DeepEqual(src.Tickets, want) {
		t.Errorf("tickets = %+v, want %+v", src.Tickets, want)
	}
	req := <-asked
	if want := map[string]any{"login": "me", "number": float64(8)}; !reflect.DeepEqual(req.Variables, want) {
		t.Errorf("variables = %v, want %v", req.Variables, want)
	}
	if !strings.Contains(req.Query, "user(login: $login)") || strings.Contains(req.Query, "organization(") {
		t.Errorf("query = %q, want the user's project", req.Query)
	}
}

// openIssue is one open issue on acme/app, with none of a board's fields.
func openIssue(n int) string {
	return fmt.Sprintf(`{"id":"i%d","type":"ISSUE","isArchived":false,"fieldValues":{"totalCount":1,"nodes":[{"__typename":"ProjectV2ItemFieldTextValue","text":"Issue %d","field":{"name":"Title"}}]},"content":{"__typename":"Issue","number":%d,"title":"Issue %d","body":null,"state":"OPEN","url":"https://github.com/acme/app/issues/%d","repository":{"nameWithOwner":"acme/app"}}}`, n, n, n, n, n)
}

// pageOf is one page of acme's project 3, as GitHub gives it under owner, "user" or "organization".
func pageOf(owner string, hasNext bool, cursor string, total int, nodes ...string) string {
	return fmt.Sprintf(`{"data":{%q:{"projectV2":{"title":"Team board","url":"https://github.com/orgs/acme/projects/3","closed":false,"items":{"totalCount":%d,"pageInfo":{"hasNextPage":%t,"endCursor":%q},"nodes":[%s]}}}}}`,
		owner, total, hasNext, cursor, strings.Join(nodes, ","))
}

func TestPullReadsAnOrganizationsProjectThroughEveryPageToTheCap(t *testing.T) {
	cfg := integrations.Config{Values: map[string]string{"project": "https://github.com/orgs/acme/projects/3/views/2", "token": testToken}}
	asked := make(chan request, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("request body: %v", err)
		}
		select {
		case asked <- req:
		default:
			t.Error("made more than three requests")
		}
		cursor, _ := req.Variables["cursor"].(string)
		fmt.Fprint(w, []string{
			pageOf("organization", true, "c1", 350, openIssue(1)),
			pageOf("organization", true, "c2", 350, openIssue(2)),
			pageOf("organization", true, "c3", 350, openIssue(3)),
		}[map[string]int{"": 0, "c1": 1, "c2": 2}[cursor]])
	}))
	defer srv.Close()

	src := pullWith(t, nil, srv.URL, cfg)
	if src.Err != nil || src.Label != "Team board" || src.More != 347 {
		t.Fatalf("source = %+v, want the project's title and 347 more items past the third page", src)
	}
	want := []integrations.Ticket{
		{Key: "acme/app#1", Title: "app#1 Issue 1", URL: "https://github.com/acme/app/issues/1"},
		{Key: "acme/app#2", Title: "app#2 Issue 2", URL: "https://github.com/acme/app/issues/2"},
		{Key: "acme/app#3", Title: "app#3 Issue 3", URL: "https://github.com/acme/app/issues/3"},
	}
	if !reflect.DeepEqual(src.Tickets, want) {
		t.Errorf("tickets = %+v, want %+v", src.Tickets, want)
	}
	for i, cursor := range []any{nil, "c1", "c2"} {
		req := <-asked
		if !strings.Contains(req.Query, "organization(login: $login)") || strings.Contains(req.Query, "user(") {
			t.Errorf("request %d asks %q, want the organization's project", i+1, req.Query)
		}
		wantVars := map[string]any{"login": "acme", "number": float64(3)}
		if cursor != nil {
			wantVars["cursor"] = cursor
		}
		if !reflect.DeepEqual(req.Variables, wantVars) {
			t.Errorf("request %d variables = %v, want %v", i+1, req.Variables, wantVars)
		}
	}
}

func TestPullExplainsWhatWentWrongWithoutTheToken(t *testing.T) {
	const unreadable = "couldn't read GitHub's answer"
	for _, c := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"unauthorized", http.StatusUnauthorized, testToken, "GitHub rejected the token"},
		{"forbidden", http.StatusForbidden, `{"message":"` + testToken + `"}`, "GitHub rejected the token"},
		{"token without the scope", http.StatusOK, `{"errors":[{"type":"INSUFFICIENT_SCOPES","message":"` + testToken + `"}]}`, "GitHub rejected the token"},
		{"server error", http.StatusInternalServerError, testToken, "GitHub answered 500"},
		{"non-JSON", http.StatusOK, "<html>" + testToken + "</html>", unreadable},
		{"no project", http.StatusOK, `{"data":{"user":{"projectV2":null}},"errors":[{"type":"NOT_FOUND","message":"Could not resolve to a ProjectV2 with the number 8."}]}`, "GitHub can't find that project, or the token can't see it"},
		{"closed project", http.StatusOK, `{"data":{"user":{"projectV2":{"title":"Old board","closed":true,"items":{"totalCount":0,"pageInfo":{"hasNextPage":false},"nodes":[]}}}}}`, "that project is closed"},
		{"no data", http.StatusOK, `{"data":{"user":{}}}`, unreadable},
		{"null data", http.StatusOK, `{"data":null}`, unreadable},
		{"missing ticket identity", http.StatusOK, pageOf("user", false, "", 1, `{"id":"i1","type":"ISSUE","content":{"__typename":"Issue","number":26,"state":"OPEN"}}`), unreadable},
		{"another GraphQL error", http.StatusOK, `{"errors":[{"type":"RATE_LIMITED","message":"Something went wrong while executing your query."}]}`, "Something went wrong while executing your query."},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(c.status)
				fmt.Fprint(w, c.body)
			}))
			defer srv.Close()
			src := pull(t, nil, srv.URL)
			if src.Err == nil || src.Err.Error() != c.want || len(src.Tickets) != 0 {
				t.Errorf("source = %+v, want %q and no tickets", src, c.want)
			}
		})
	}
}

func TestPullReportsAnUnreachableGitHub(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	src := pull(t, nil, srv.URL)
	if src.Err == nil || src.Err.Error() != "Can't reach GitHub" {
		t.Errorf("error = %v, want Can't reach GitHub", src.Err)
	}
}

func TestPullGivesUpOnASlowGitHub(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	src := pull(t, &http.Client{Timeout: 100 * time.Millisecond}, srv.URL)
	if src.Err == nil || src.Err.Error() != "Can't reach GitHub" {
		t.Errorf("error = %v, want Can't reach GitHub", src.Err)
	}
}

func TestPullRefusesAnAddressThatIsNotAProject(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("asked GitHub about an address that isn't a project")
	}))
	defer srv.Close()
	for _, address := range []string{
		"github.com/users/me/projects/8", "ftp://github.com/users/me/projects/8", "https://github.com/me/whatnow",
		"https://github.com/users/me/projects/", "https://github.com/users/me/projects/eight",
		"https://github.com/users/me/projects/8?filter=x", "https://", "",
	} {
		t.Run(address, func(t *testing.T) {
			cfg := integrations.Config{Values: map[string]string{"project": address, "token": testToken}}
			src := pullWith(t, nil, srv.URL, cfg)
			if src.Err == nil || src.Err.Error() != "that isn't a GitHub project's address" || src.Label != "GitHub" {
				t.Errorf("source = %+v, want that isn't a GitHub project's address", src)
			}
		})
	}
}

func TestProjectAtReadsTheAddressTheBrowserShows(t *testing.T) {
	for address, want := range map[string]project{
		"https://github.com/users/me/projects/8":               {login: "me", number: 8},
		"https://github.com/users/me/projects/8/views/1":       {login: "me", number: 8},
		"https://github.com/users/me/projects/8/views/1/":      {login: "me", number: 8},
		"https://github.com/orgs/acme/projects/3/insights/4":   {login: "acme", organization: true, number: 3},
		"  https://github.com/orgs/acme/projects/300/views/7 ": {login: "acme", organization: true, number: 300},
	} {
		if got, ok := projectAt(address); !ok || got != want {
			t.Errorf("projectAt(%q) = %+v, %v, want %+v", address, got, ok, want)
		}
	}
}

func TestStatesSaysWhichTicketsAreClosed(t *testing.T) {
	asked := make(chan request, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("request body: %v", err)
		}
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			t.Error("missing or incorrect token authorization")
		}
		select {
		case asked <- req:
		default:
			t.Error("made more than one request")
		}
		fmt.Fprint(w, `{"data":{"r0":{"t0":{"state":"CLOSED"},"t1":{"state":"OPEN"},"t2":null},"r1":{"t3":{"state":"MERGED"}}},"errors":[{"type":"NOT_FOUND","path":["r0","t2"],"message":"Could not resolve to an Issue with the number of 9."}]}`)
	}))
	defer srv.Close()
	link := func(path string) string { return srv.URL + path }
	refs := []domain.Ref{
		{Label: "me/whatnow#26", URL: link("/me/whatnow/issues/26")},
		{Label: "me/workspace#40", URL: link("/me/workspace/pull/40")},
		{Label: "me/whatnow#27", URL: link("/me/whatnow/issues/27")},
		{Label: "me/whatnow#9", URL: link("/me/whatnow/issues/9")},
		{Label: "me/whatnow#26", URL: link("/me/whatnow/issues/26")},
		// Another forge's ticket, another integration's ticket, and a link that isn't a ticket.
		{Label: "acme/other#1", URL: "https://forge.example/acme/other/issues/1"},
		{Label: "ENG-1", URL: "https://linear.app/acme/issue/ENG-1"},
		{Label: "me/whatnow", URL: link("/me/whatnow")},
	}

	states, err := NewAt(nil, srv.URL).States(context.Background(), settings(t), refs)

	if err != nil {
		t.Fatalf("States: %v", err)
	}
	want := map[string]bool{"me/whatnow#26": true, "me/whatnow#27": false, "me/workspace#40": true}
	if !reflect.DeepEqual(states, want) {
		t.Errorf("states = %v, want %v", states, want)
	}
	wantQuery := `query{r0:repository(owner:"me",name:"whatnow"){t0:issue(number:26){state}t1:issue(number:27){state}t2:issue(number:9){state}}` +
		`r1:repository(owner:"me",name:"workspace"){t3:pullRequest(number:40){state}}}`
	if req := <-asked; req.Query != wantQuery || len(req.Variables) != 0 {
		t.Errorf("request = %+v, want %s", req, wantQuery)
	}
}

// settings is the integration's saved settings for a pull, or for following tickets.
func settings(t *testing.T) integrations.Config {
	t.Helper()
	return integrations.Config{Values: map[string]string{"project": testProject, "token": testToken}}
}

func TestStatesExplainsWhatWentWrongWithoutTheToken(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"unauthorized", http.StatusUnauthorized, testToken, "GitHub rejected the token"},
		{"forbidden", http.StatusForbidden, `{"message":"` + testToken + `"}`, "GitHub rejected the token"},
		{"token without the scope", http.StatusOK, `{"errors":[{"type":"INSUFFICIENT_SCOPES","message":"` + testToken + `"}]}`, "GitHub rejected the token"},
		{"server error", http.StatusBadGateway, testToken, "GitHub answered 502"},
		{"non-JSON", http.StatusOK, "<html>" + testToken + "</html>", "couldn't read GitHub's answer"},
		{"another GraphQL error", http.StatusOK, `{"errors":[{"type":"RATE_LIMITED","message":"Something went wrong while executing your query."}]}`, "Something went wrong while executing your query."},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(c.status)
				fmt.Fprint(w, c.body)
			}))
			defer srv.Close()
			states, err := NewAt(nil, srv.URL).States(context.Background(), settings(t), []domain.Ref{followed(srv.URL, "me/whatnow#26", "/me/whatnow/issues/26")})
			if err == nil || err.Error() != c.want || len(states) != 0 {
				t.Errorf("states %v, err %v, want %q and nothing", states, err, c.want)
			}
			if strings.Contains(fmt.Sprint(err), testToken) {
				t.Error("error contains the token")
			}
		})
	}
}

// followed is one ref a task made of a ticket carries: the ticket's key, and its link at host.
func followed(host, key, path string) domain.Ref {
	return domain.Ref{Label: key, URL: host + path}
}

func TestStatesAsksNothingWhenNoLinkIsOneOfItsTickets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("asked GitHub about links that aren't its tickets")
	}))
	srv.Close()
	refs := []domain.Ref{
		{Label: "acme/other#1", URL: "https://github.com/acme/other/issues/1"},
		{Label: "a link in passing", URL: "https://" + strings.TrimPrefix(srv.URL, "http://") + "/me/whatnow/issues/26"},
		{},
	}
	states, err := NewAt(nil, srv.URL).States(context.Background(), settings(t), refs)
	if err != nil || len(states) != 0 {
		t.Errorf("states %v, err %v, want nothing", states, err)
	}
}

func TestStatesFollowsOnlyLinksOnGitHub(t *testing.T) {
	g := NewAt(nil, "")
	for _, c := range []struct {
		ref  domain.Ref
		want bool
	}{
		{domain.Ref{Label: "me/whatnow#26", URL: "https://github.com/me/whatnow/issues/26"}, true},
		{domain.Ref{Label: "me/workspace#40", URL: "https://github.com/me/workspace/pull/40"}, true},
		{domain.Ref{Label: "me/whatnow#26", URL: "https://api.github.com/repos/me/whatnow/issues/26"}, false},
		{domain.Ref{Label: "me/whatnow#26", URL: "https://forge.example/me/whatnow/issues/26"}, false},
		{domain.Ref{Label: "#26", URL: "https://github.com/me/whatnow/issues/26"}, false},
	} {
		if _, ok := g.ticket(c.ref); ok != c.want {
			t.Errorf("ticket(%+v) ok = %v, want %v", c.ref, !c.want, c.want)
		}
	}
}

func TestStatesAsksAboutManyTicketsInBatches(t *testing.T) {
	requests := make(chan int, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("request body: %v", err)
		}
		// Answer every alias the request names, closed past number 55.
		aliases := regexp.MustCompile(`(t\d+):(issue|pullRequest)\(number:(\d+)\)`).FindAllStringSubmatch(req.Query, -1)
		requests <- len(aliases)
		var body strings.Builder
		body.WriteString(`{"data":{"r0":{`)
		for i, a := range aliases {
			if i > 0 {
				body.WriteString(",")
			}
			state := "OPEN"
			if n, _ := strconv.Atoi(a[3]); n > 55 {
				state = "CLOSED"
			}
			fmt.Fprintf(&body, "%q:{%q:%q}", a[1], "state", state)
		}
		body.WriteString(`}}}`)
		fmt.Fprint(w, body.String())
	}))
	defer srv.Close()
	var refs []domain.Ref
	for n := 1; n <= 60; n++ {
		refs = append(refs, followed(srv.URL, "me/whatnow#"+strconv.Itoa(n), "/me/whatnow/issues/"+strconv.Itoa(n)))
	}

	states, err := NewAt(nil, srv.URL).States(context.Background(), settings(t), refs)

	if err != nil || len(states) != 60 || !states["me/whatnow#56"] || states["me/whatnow#55"] {
		t.Fatalf("states %d, err %v, want 60 with 56 closed and 55 open", len(states), err)
	}
	if a, b := <-requests, <-requests; a != maxLookups || b != 10 {
		t.Errorf("asked about %d then %d tickets, want %d then 10", a, b, maxLookups)
	}
}
