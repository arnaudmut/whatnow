// Package forgejo offers open issues from repositories owned by the token's user.
package forgejo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jameynakama/whatnow/internal/integrations"
)

var (
	errBadAddress  = errors.New("that isn't a Forgejo address")
	errUnreachable = errors.New("Can't reach Forgejo")
	errRejected    = errors.New("Forgejo rejected the token")
	errUnreadable  = errors.New("couldn't read Forgejo's answer")
)

// Forgejo is the Forgejo integration.
type Forgejo struct {
	client *http.Client
}

// New returns the integration with the given HTTP client, or the default client if nil.
func New(client *http.Client) *Forgejo {
	if client == nil {
		client = http.DefaultClient
	}
	apiClient := *client
	// The address should point directly at Forgejo so the token stays at that address.
	apiClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Forgejo{client: &apiClient}
}

func (*Forgejo) ID() string                { return "forgejo" }
func (*Forgejo) Name() string              { return "Forgejo" }
func (*Forgejo) Pulls() integrations.Pulls { return integrations.PullsTickets }

func (*Forgejo) Fields() []integrations.Field {
	return []integrations.Field{
		{Key: "url", Label: "Address", Kind: integrations.Text, Required: true, Help: "Your Forgejo's address, such as https://codeberg.org"},
		{Key: "token", Label: "Access token", Kind: integrations.Secret, Required: true, Help: "In Forgejo: Settings → Applications → Generate new token, with read access to issues and to your user"},
	}
}

// Pull offers tickets independently of the day's window.
func (f *Forgejo) Pull(ctx context.Context, cfg integrations.Config, _, _ time.Time) []integrations.Source {
	base, err := url.Parse(strings.TrimSpace(cfg.Values["url"]))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Hostname() == "" ||
		base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" {
		return []integrations.Source{{Label: f.Name(), Err: errBadAddress}}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	src := integrations.Source{Label: base.Host}
	src.Tickets, src.More, src.Err = f.search(ctx, base, cfg.Values["token"])
	return []integrations.Source{src}
}

type issue struct {
	Number     int    `json:"number"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	URL        string `json:"html_url"`
	Repository struct {
		FullName string `json:"full_name"`
		Name     string `json:"name"`
	} `json:"repository"`
}

func (f *Forgejo) search(ctx context.Context, base *url.URL, token string) ([]integrations.Ticket, int, error) {
	var user struct {
		Login string `json:"login"`
	}
	if _, err := f.get(ctx, base.JoinPath("api/v1/user"), token, &user); err != nil {
		return nil, 0, err
	}
	if user.Login == "" {
		return nil, 0, errUnreadable
	}
	search := base.JoinPath("api/v1/repos/issues/search")
	search.RawQuery = url.Values{"state": {"open"}, "type": {"issues"}, "owner": {user.Login}, "limit": {"50"}}.Encode()
	var issues []issue
	total, err := f.get(ctx, search, token, &issues)
	if err != nil {
		return nil, 0, err
	}
	if issues == nil {
		return nil, 0, errUnreadable
	}
	tickets := make([]integrations.Ticket, 0, len(issues))
	for _, i := range issues {
		if i.Number <= 0 || i.Repository.FullName == "" || i.Repository.Name == "" {
			return nil, 0, errUnreadable
		}
		number := "#" + strconv.Itoa(i.Number)
		tickets = append(tickets, integrations.Ticket{
			Key:   i.Repository.FullName + number,
			Title: i.Repository.Name + number + " " + i.Title,
			Notes: i.Body,
			URL:   i.URL,
		})
	}
	more := max(total, len(tickets)) - len(tickets)
	return tickets, more, nil
}

// get uses fixed messages because client errors and response bodies can contain the token.
func (f *Forgejo) get(ctx context.Context, endpoint *url.URL, token string, answer any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return 0, errBadAddress
	}
	req.Header.Set("Authorization", "token "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		return 0, errUnreachable
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return 0, errRejected
	default:
		return 0, fmt.Errorf("Forgejo answered %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, errUnreachable
	}
	if err := json.Unmarshal(body, answer); err != nil {
		return 0, errUnreadable
	}
	total, _ := strconv.Atoi(resp.Header.Get("X-Total-Count"))
	return total, nil
}
