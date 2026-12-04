package tradexyz

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/sync/errgroup"
)

const DocsURL = "https://docs.trade.xyz"

type MarketSpecification struct {
	Symbol, DiscoveryBound, ExternalHours, InternalHours, ExternalLink, Underlying string
}

// Schedules are published as an HTML specification table in Markdown and
// linked regional documents. The index identifies markets by their venue key.
type ScheduleDocuments struct {
	Markets                                                              map[string]MarketSpecification
	Holidays, USStocks, IndiaStocks, KoreaStocks, KoreaIndex, JapanIndex string
}

type ScheduleClient struct {
	base string
	http *http.Client
}

func NewScheduleClient(base string, client *http.Client) *ScheduleClient {
	return &ScheduleClient{strings.TrimRight(base, "/"), httpClient(client)}
}

func (c *ScheduleClient) Documents(ctx context.Context) (ScheduleDocuments, error) {
	var docs ScheduleDocuments
	var index, consolidated string
	group, ctx := errgroup.WithContext(ctx)
	for path, dest := range map[string]*string{
		"/perpetuals/specifications-and-schedules/specification-index.md": &index,
		"/consolidated-resources/specification-index.md":                  &consolidated,
		"/perpetuals/specifications-and-schedules/holiday-closures.md":    &docs.Holidays,
		"/perpetuals/markets/stocks/us.md":                                &docs.USStocks,
		"/perpetuals/markets/stocks/india.md":                             &docs.IndiaStocks,
		"/perpetuals/markets/stocks/korea.md":                             &docs.KoreaStocks,
		"/perpetuals/markets/equity-indices/korea.md":                     &docs.KoreaIndex,
		"/perpetuals/markets/equity-indices/japan.md":                     &docs.JapanIndex,
	} {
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
	if err := group.Wait(); err != nil {
		return ScheduleDocuments{}, err
	}
	docs.Markets = make(map[string]MarketSpecification)
	// Both published indexes contain listings absent from the other. Prefer the
	// canonical specification when both editions cover the same market.
	for _, raw := range []string{consolidated, index} {
		rows, err := parseIndex(raw)
		if err != nil {
			return ScheduleDocuments{}, err
		}
		for symbol, spec := range rows {
			docs.Markets[symbol] = spec
		}
	}
	return docs, nil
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
