package forgejo

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jameynakama/whatnow/internal/integrations"
)

const testToken = "forgejo-test-token"

const testIssues = `[
	{"number":26,"title":"Pick issues","body":"## Details\n- Keep the Markdown","html_url":"https://forge.example/me/whatnow/issues/26","repository":{"full_name":"me/whatnow","name":"whatnow"}},
	{"number":3,"title":"Fix a bug","body":null,"html_url":"https://forge.example/me/workspace/issues/3","repository":{"full_name":"me/workspace","name":"workspace"}}
]`

func pull(t *testing.T, client *http.Client, address string) integrations.Source {
	t.Helper()
	cfg := integrations.Config{Values: map[string]string{"url": address, "token": testToken}}
	sources := New(client).Pull(context.Background(), cfg, time.Time{}, time.Time{})
	if len(sources) != 1 {
		t.Fatalf("got %d sources, want 1", len(sources))
	}
	if err := sources[0].Err; err != nil && strings.Contains(err.Error(), testToken) {
		t.Fatal("pull error contains the token")
	}
	return sources[0]
}

func TestPullOffersTheUsersOpenIssuesInForgejoOrder(t *testing.T) {
	paths := make(chan string, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case paths <- r.URL.Path:
		default:
			t.Error("made more than two requests")
		}
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if r.Header.Get("Authorization") != "token "+testToken {
			t.Error("missing or incorrect token authorization")
		}
		switch r.URL.Path {
		case "/forge/api/v1/user":
			fmt.Fprint(w, `{"login":"me+other"}`)
		case "/forge/api/v1/repos/issues/search":
			want := url.Values{"state": {"open"}, "type": {"issues"}, "owner": {"me+other"}, "limit": {"50"}}
			if got := r.URL.Query(); !reflect.DeepEqual(got, want) {
				t.Errorf("search = %v, want %v", got, want)
			}
			w.Header().Set("X-Total-Count", "5")
			fmt.Fprint(w, testIssues)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	src := pull(t, nil, srv.URL+"/forge/")
	if src.Err != nil || src.Label != strings.TrimPrefix(srv.URL, "http://") || src.More != 3 {
		t.Fatalf("source = %+v, want the forge's host, 3 more issues and no error", src)
	}
	want := []integrations.Ticket{
		{Key: "me/whatnow#26", Title: "whatnow#26 Pick issues", Notes: "## Details\n- Keep the Markdown", URL: "https://forge.example/me/whatnow/issues/26"},
		{Key: "me/workspace#3", Title: "workspace#3 Fix a bug", URL: "https://forge.example/me/workspace/issues/3"},
	}
	if !reflect.DeepEqual(src.Tickets, want) {
		t.Errorf("tickets = %+v, want %+v", src.Tickets, want)
	}
	if len(paths) != 2 {
		t.Fatalf("got %d requests, want exactly 2", len(paths))
	}
	if first, second := <-paths, <-paths; first != "/forge/api/v1/user" || second != "/forge/api/v1/repos/issues/search" {
		t.Errorf("requested %s then %s, want the user then the issue search", first, second)
	}
}

func TestPullShowsNoMoreIssuesWithoutALargerCount(t *testing.T) {
	for name, total := range map[string]string{"missing": "", "smaller": "1", "negative": "-1", "invalid": "unknown"} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/user" {
					fmt.Fprint(w, `{"login":"me"}`)
					return
				}
				if total != "" {
					w.Header().Set("X-Total-Count", total)
				}
				fmt.Fprint(w, testIssues)
			}))
			defer srv.Close()
			src := pull(t, nil, srv.URL)
			if src.Err != nil || len(src.Tickets) != 2 || src.More != 0 {
				t.Errorf("source = %+v, want two issues and no more", src)
			}
		})
	}
}

func TestPullExplainsWhatWentWrongWithoutTheToken(t *testing.T) {
	const unreadable = "couldn't read Forgejo's answer"
	for _, c := range []struct {
		name, path string
		status     int
		body, want string
	}{
		{"unauthorized", "/api/v1/user", http.StatusUnauthorized, testToken, "Forgejo rejected the token"},
		{"forbidden", "/api/v1/repos/issues/search", http.StatusForbidden, testToken, "Forgejo rejected the token"},
		{"redirect", "/api/v1/user", http.StatusFound, "", "Forgejo answered 302"},
		{"server error", "/api/v1/repos/issues/search", http.StatusInternalServerError, testToken, "Forgejo answered 500"},
		{"non-JSON", "/api/v1/repos/issues/search", http.StatusOK, "<html>" + testToken + "</html>", unreadable},
		{"no login", "/api/v1/user", http.StatusOK, `{"message":"` + testToken + `"}`, unreadable},
		{"wrong search shape", "/api/v1/repos/issues/search", http.StatusOK, `{}`, unreadable},
		{"null search", "/api/v1/repos/issues/search", http.StatusOK, `null`, unreadable},
		{"missing issue identity", "/api/v1/repos/issues/search", http.StatusOK, `[{"number":26}]`, unreadable},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == c.path {
					if c.status == http.StatusFound {
						w.Header().Set("Location", "/other-forge")
					}
					w.WriteHeader(c.status)
					fmt.Fprint(w, c.body)
					return
				}
				if r.URL.Path == "/api/v1/user" {
					fmt.Fprint(w, `{"login":"me"}`)
					return
				}
				t.Error("made an unexpected request after the user request failed")
				http.NotFound(w, r)
			}))
			defer srv.Close()
			src := pull(t, nil, srv.URL)
			if src.Err == nil || src.Err.Error() != c.want || len(src.Tickets) != 0 {
				t.Errorf("source = %+v, want %q and no tickets", src, c.want)
			}
		})
	}
}

func TestPullReportsAnUnreachableForge(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	src := pull(t, nil, srv.URL)
	if src.Err == nil || src.Err.Error() != "Can't reach Forgejo" {
		t.Errorf("error = %v, want Can't reach Forgejo", src.Err)
	}
}

func TestPullGivesUpOnASlowForge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	src := pull(t, &http.Client{Timeout: 100 * time.Millisecond}, srv.URL)
	if src.Err == nil || src.Err.Error() != "Can't reach Forgejo" {
		t.Errorf("error = %v, want Can't reach Forgejo", src.Err)
	}
}

func TestPullRefusesAnAddressWithoutAnHTTPHost(t *testing.T) {
	for _, address := range []string{"forge.example", "ftp://forge.example", "https://", "http:forge.example"} {
		t.Run(address, func(t *testing.T) {
			src := pull(t, nil, address)
			if src.Err == nil || src.Err.Error() != "that isn't a Forgejo address" {
				t.Errorf("error = %v, want that isn't a Forgejo address", src.Err)
			}
		})
	}
}
