package integrations_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/jameynakama/whatnow/internal/domain"
	"github.com/jameynakama/whatnow/internal/integrations"
	"github.com/jameynakama/whatnow/internal/integrations/github"
	"github.com/jameynakama/whatnow/internal/secrets"
)

var lookupAlias = regexp.MustCompile(`(t\d+):\w+\(number:(\d+)\)\{state\}`)

// TestGitHubClosingATicketMarksItsTaskDone runs the real runner and the real GitHub integration
// against one fake: a picked ticket's task is marked done once the fake closes it, and the ticket
// is offered again once the fake reopens it.
func TestGitHubClosingATicketMarksItsTaskDone(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	closed := map[string]bool{}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Query string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("request body: %v", err)
		}
		if strings.Contains(req.Query, "projectV2") {
			issue := func(n int) string {
				return fmt.Sprintf(`{"id":"i%d","type":"ISSUE","isArchived":false,"fieldValues":{"nodes":[]},"content":{"__typename":"Issue","number":%d,"title":"Issue %d","body":null,"state":"OPEN","url":%q,"repository":{"nameWithOwner":"kevin/whatnow"}}}`,
					n, n, n, fmt.Sprintf("%s/kevin/whatnow/issues/%d", srv.URL, n))
			}
			fmt.Fprintf(w, `{"data":{"user":{"projectV2":{"title":"Team board","items":{"totalCount":2,"pageInfo":{"hasNextPage":false},"nodes":[%s,%s]}}}}}`, issue(26), issue(27))
			return
		}
		var states []string
		for _, m := range lookupAlias.FindAllStringSubmatch(req.Query, -1) {
			state := "OPEN"
			if closed[m[2]] {
				state = "CLOSED"
			}
			states = append(states, fmt.Sprintf(`%q:{"state":%q}`, m[1], state))
		}
		fmt.Fprintf(w, `{"data":{"r0":{%s}}}`, strings.Join(states, ","))
	}))
	defer srv.Close()
	runner := integrations.NewRunner(e.db, e.svc, e.hub, loc, func() time.Time { return now }, secrets.Keychain{}, github.NewAt(nil, srv.URL))
	if _, err := runner.Save(ctx, "github", integrations.Update{Values: map[string]string{"project": "https://github.com/users/kevin/projects/8", "token": "github-e2e"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.SetEnabled(ctx, "github", true); err != nil {
		t.Fatal(err)
	}

	res, err := runner.Pull(ctx, "github")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{"kevin/whatnow#26", "kevin/whatnow#27"}, offered(res)); diff != "" {
		t.Fatalf("offered (-want +got):\n%s", diff)
	}
	_, tasks, err := runner.Add(ctx, "github", []integrations.Ticket{{Key: "kevin/whatnow#26", Title: "whatnow#26 Issue 26", URL: srv.URL + "/kevin/whatnow/issues/26"}})
	if err != nil || len(tasks) != 1 {
		t.Fatalf("added %v, %v", tasks, err)
	}

	// GitHub closes the ticket: the next pull marks its task done.
	closed["26"] = true
	if res, err = runner.Pull(ctx, "github"); err != nil {
		t.Fatal(err)
	}
	if res.Closed != 1 || res.BatchID == 0 {
		t.Errorf("result = %+v, want one task marked done in a batch", res)
	}
	if got, err := e.svc.GetTask(ctx, tasks[0].ID); err != nil || got.Status != domain.StatusDone {
		t.Errorf("task is %s, %v, want done", got.Status, err)
	}
	if diff := cmp.Diff([]string{"kevin/whatnow#27"}, offered(res)); diff != "" {
		t.Errorf("offered (-want +got):\n%s", diff)
	}

	// GitHub opens it again: the next pull offers it past the done task.
	closed["26"] = false
	if res, err = runner.Pull(ctx, "github"); err != nil {
		t.Fatal(err)
	}
	if res.Closed != 0 {
		t.Errorf("result = %+v, want nothing marked done", res)
	}
	if diff := cmp.Diff([]string{"kevin/whatnow#26", "kevin/whatnow#27"}, offered(res)); diff != "" {
		t.Errorf("offered after the reopen (-want +got):\n%s", diff)
	}
}
