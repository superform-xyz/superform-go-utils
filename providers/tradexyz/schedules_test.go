package tradexyz

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const columns = "<tr><th>External Session Hours</th><th>Discovery Bound</th><th>Internal Session Hours</th><th>Underlying</th></tr>"

func TestScheduleDocuments(t *testing.T) {
	for _, failure := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("method %s", r.Method)
			}
			if failure && strings.HasSuffix(r.URL.Path, "india.md") {
				http.Error(w, "unavailable", 503)
				return
			}
			if !strings.HasSuffix(r.URL.Path, "specification-index.md") {
				fmt.Fprint(w, "# Published hours")
				return
			}
			const row = `<tr data-market-coin="xyz:%s"><td>Refer to <a href="/hours#open">hours</a></td><td>%s</td><td>weekends</td><td>index</td></tr>`
			rows := fmt.Sprintf(row, "A", "±5%")
			if strings.HasPrefix(r.URL.Path, "/consolidated-resources/") {
				rows = fmt.Sprintf(row, "A", "±2%") + fmt.Sprintf(row, "B", "10%")
			}
			fmt.Fprint(w, "# Specifications\n<table>"+columns+rows+"</table>")
		}))
		docs, err := NewScheduleClient(server.URL, server.Client()).Documents(t.Context())
		server.Close()
		if failure {
			if err == nil || len(docs.Markets) != 0 {
				t.Fatal("incomplete fetch returned a snapshot")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		a := docs.Markets["xyz:A"]
		if len(docs.Markets) != 2 || a.DiscoveryBound != "±5%" || a.ExternalHours != "Refer to hours" || a.ExternalLink != "/hours#open" || docs.Holidays != "# Published hours" {
			t.Fatalf("unexpected published schedule: %+v", docs)
		}
	}
}

func TestInvalidScheduleIndex(t *testing.T) {
	for _, raw := range []string{"# empty", `<table><tr data-market-coin="xyz:A"><td>A</td></tr></table>`} {
		if _, err := parseIndex(raw); err == nil {
			t.Fatal("accepted an incomplete index")
		}
	}
}
