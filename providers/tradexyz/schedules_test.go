package tradexyz

import (
	"fmt"
	"maps"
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
			switch {
			case failure && r.URL.Path == "/hours.md":
				http.Error(w, "unavailable", 503)
			case r.URL.Path == "/llms.txt":
				fmt.Fprint(w, "# Docs\n- [Korea](/perpetuals/markets/stocks/korea.md): stocks\n- [About](/index.md): about")
			case strings.HasSuffix(r.URL.Path, "specification-index.md"):
				const row = `<tr data-market-coin="xyz:%s"><td>Refer to <a href="%s">hours</a></td><td>%s</td><td>weekends</td><td>index</td></tr>`
				rows := fmt.Sprintf(row, "A", "/hours#open", "±5%")
				if strings.HasPrefix(r.URL.Path, "/consolidated-resources/") {
					rows = fmt.Sprintf(row, "A", "/hours#open", "±2%") + fmt.Sprintf(row, "B", "https://example.com/calendar", "10%")
				}
				fmt.Fprint(w, "# Specifications\n<table>"+columns+rows+"</table>")
			default:
				fmt.Fprint(w, "# Published "+r.URL.Path)
			}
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
		if len(docs.Markets) != 2 || a.DiscoveryBound != "±5%" || a.ExternalHours != "Refer to hours" || a.ExternalLink != "/hours#open" {
			t.Fatalf("unexpected markets: %+v", docs.Markets)
		}
		// Index market pages and linked pages are fetched; other documentation and external links are not.
		want := map[string]string{"/hours": "# Published /hours.md", "/perpetuals/markets/stocks/korea": "# Published /perpetuals/markets/stocks/korea.md"}
		if docs.Holidays != "# Published /perpetuals/specifications-and-schedules/holiday-closures.md" || !maps.Equal(docs.Pages, want) {
			t.Fatalf("unexpected pages: %q %q", docs.Holidays, docs.Pages)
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
