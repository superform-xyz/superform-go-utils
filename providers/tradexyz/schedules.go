package tradexyz

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/sync/errgroup"
)

const DocsURL = "https://docs.trade.xyz"

// Documentation paths the schedule publication is read from.
const (
	specificationIndex = "/perpetuals/specifications-and-schedules/specification-index.md"
	consolidatedIndex  = "/consolidated-resources/specification-index.md"
	holidayClosures    = "/perpetuals/specifications-and-schedules/holiday-closures.md"
	documentationIndex = "/llms.txt"
	marketsSection     = "/perpetuals/markets/"
)

// pageFetches bounds concurrent documentation requests.
const pageFetches = 8

type MarketSpecification struct {
	Symbol, DiscoveryBound, ExternalHours, InternalHours, ExternalLink, Underlying string
}

// Schedules are published as an HTML specification table in Markdown and
// regional documents. The index identifies markets by their venue key.
type ScheduleDocuments struct {
	Markets  map[string]MarketSpecification
	Holidays string
	// Pages holds regional Markdown documents by documentation path without ".md": every page
	// the documentation index lists under the markets section, and every page a specification
	// links to.
	Pages map[string]string
}

type ScheduleClient struct {
	base string
	http *http.Client
}

func NewScheduleClient(base string, client *http.Client) *ScheduleClient {
	return &ScheduleClient{strings.TrimRight(base, "/"), httpClient(client)}
}

// Documents fetches the publication. Any failed request fails the snapshot, so callers keep their
// last complete one.
func (c *ScheduleClient) Documents(ctx context.Context) (ScheduleDocuments, error) {
	var index, consolidated, holidays, catalog string
	if err := c.fetch(ctx, map[string]*string{
		specificationIndex: &index,
		consolidatedIndex:  &consolidated,
		holidayClosures:    &holidays,
		documentationIndex: &catalog,
	}); err != nil {
		return ScheduleDocuments{}, err
	}
	docs := ScheduleDocuments{Markets: map[string]MarketSpecification{}, Holidays: holidays, Pages: map[string]string{}}
	// Both published indexes contain listings absent from the other. Prefer the
	// canonical specification when both editions cover the same market.
	for _, raw := range []string{consolidated, index} {
		rows, err := parseIndex(raw)
		if err != nil {
			return ScheduleDocuments{}, err
		}
		maps.Copy(docs.Markets, rows)
	}
	pages := map[string]*string{}
	add := func(path string) {
		if _, ok := pages[path+".md"]; !ok {
			pages[path+".md"] = new(string)
		}
	}
	for _, m := range catalogLink.FindAllStringSubmatch(catalog, -1) {
		add(m[1])
	}
	for _, spec := range docs.Markets {
		if path, ok := docsPath(spec.ExternalLink); ok {
			add(path)
		}
	}
	if err := c.fetch(ctx, pages); err != nil {
		return ScheduleDocuments{}, err
	}
	for path, page := range pages {
		docs.Pages[strings.TrimSuffix(path, ".md")] = *page
	}
	return docs, nil
}

// catalogLink matches a markets page in the documentation index: "- [Korea](/perpetuals/markets/stocks/korea.md)".
var catalogLink = regexp.MustCompile(`\]\((` + regexp.QuoteMeta(marketsSection) + `[^)\s]+)\.md\)`)

// docsPath returns the documentation path a link names, without its anchor or ".md".
func docsPath(link string) (string, bool) {
	link = strings.TrimPrefix(link, DocsURL)
	path, _, _ := strings.Cut(link, "#")
	path = strings.TrimSuffix(path, ".md")
	return path, strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") && len(path) > 1
}

// fetch reads each documentation path into its destination. Each must be published Markdown.
func (c *ScheduleClient) fetch(ctx context.Context, paths map[string]*string) error {
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(pageFetches)
	for path, dest := range paths {
		group.Go(func() error {
			body, err := get(ctx, c.http, c.base+path)
			if err != nil {
				return fmt.Errorf("trade.xyz %s: %w", path, err)
			}
			page := strings.TrimSpace(string(body))
			if !strings.HasPrefix(page, "# ") {
				return fmt.Errorf("trade.xyz %s: expected a published Markdown document", path)
			}
			*dest = page
			return nil
		})
	}
	return group.Wait()
}

func parseIndex(raw string) (map[string]MarketSpecification, error) {
	doc, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		return nil, err
	}
	rows := make(map[string]MarketSpecification)
	for table := range doc.Descendants() {
		if table.Data != "table" {
			continue
		}
		columns := map[string]int{}
		for tr := range table.Descendants() {
			if tr.Data != "tr" {
				continue
			}
			var cells []*html.Node
			for td := range tr.ChildNodes() {
				switch td.Data {
				case "th":
					columns[cellText(td)] = len(cells)
					cells = append(cells, td)
				case "td":
					cells = append(cells, td)
				}
			}
			symbol := attribute(tr, "data-market-coin")
			if symbol == "" {
				continue
			}
			if !strings.HasPrefix(symbol, "xyz:") || len(symbol) == 4 {
				return nil, fmt.Errorf("invalid market key %q", symbol)
			}
			for _, name := range []string{"Discovery Bound", "External Session Hours", "Internal Session Hours", "Underlying"} {
				i, ok := columns[name]
				if !ok || i >= len(cells) {
					return nil, fmt.Errorf("missing %s on %s", name, symbol)
				}
			}
			external := cells[columns["External Session Hours"]]
			spec := MarketSpecification{
				Symbol: symbol, DiscoveryBound: cellText(cells[columns["Discovery Bound"]]),
				ExternalHours: cellText(external), InternalHours: cellText(cells[columns["Internal Session Hours"]]),
				Underlying: cellText(cells[columns["Underlying"]]),
			}
			for n := range external.Descendants() {
				if n.Data == "a" {
					spec.ExternalLink = attribute(n, "href")
					break
				}
			}
			if _, exists := rows[symbol]; exists {
				return nil, fmt.Errorf("duplicate market key %s", symbol)
			}
			rows[symbol] = spec
		}
	}
	if len(rows) == 0 {
		return nil, errors.New("trade.xyz index contains no market specifications")
	}
	return rows, nil
}

func attribute(node *html.Node, key string) string {
	for _, a := range node.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func cellText(node *html.Node) string {
	var parts []string
	for n := range node.Descendants() {
		if n.Type == html.TextNode {
			parts = append(parts, n.Data)
		}
	}
	return strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
}
