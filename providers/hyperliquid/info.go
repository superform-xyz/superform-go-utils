// Package hyperliquid implements Hyperliquid's wire protocol without application
// eligibility, caching, budgeting, or execution policy.
package hyperliquid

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
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/superform-xyz/superform-go-utils/pkg/http_client"
)

const MainnetInfoURL = "https://api.hyperliquid.xyz/info"

var (
	ErrRateLimited    = errors.New("hyperliquid: rate limited by upstream")
	ErrInvalidAddress = errors.New("hyperliquid: invalid address")
	addressPattern    = regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)
)

// NormalizeAddress validates an EVM address before using it in a wire request.
func NormalizeAddress(address string) (string, error) {
	trimmed := strings.TrimSpace(address)
	if !addressPattern.MatchString(trimmed) {
		return "", fmt.Errorf("%w: %q", ErrInvalidAddress, address)
	}
	return strings.ToLower(trimmed), nil
}

// HTTPDoer lets callers inject their transport, timeout, and instrumentation.
// Custom implementations must send a single attempt without following redirects.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

// HTTPError describes a non-success status. Public info endpoints may include
// up to 512 bytes of provider detail. Custom endpoints omit the body.
type HTTPError struct {
	StatusCode int
	Body       string
}

func (e *HTTPError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("hyperliquid: unexpected status %d", e.StatusCode)
	}
	return fmt.Sprintf("hyperliquid: unexpected status %d: %s", e.StatusCode, e.Body)
}

// ErrorKind identifies the phase of a failed request for caller instrumentation.
type ErrorKind string

const (
	ErrorEncode    ErrorKind = "encode"
	ErrorRequest   ErrorKind = "request"
	ErrorTransport ErrorKind = "transport"
	ErrorDecode    ErrorKind = "decode"
)

type RequestError struct {
	Kind ErrorKind
	Err  error
}

func (e *RequestError) Error() string { return e.Err.Error() }
func (e *RequestError) Unwrap() error { return e.Err }

// Response describes the actual HTTP attempt, including unsuccessful requests.
// Dispatched means Do was invoked; it does not establish server receipt.
type Response struct {
	Dispatched bool
	StatusCode int
	Date       string
}

// InfoClient performs reads only. It does not retry or reserve request budget.
// A caller-supplied transport must not retry implicitly if exact accounting is
// required. Signed exchange writes have a separate dispatch lifecycle.
type InfoClient struct {
	endpoint      string
	httpClient    HTTPDoer
	responseLimit int64
	private       bool
}

type InfoOption func(*InfoClient)

// WithHTTPClient supplies the transport for info requests. A nil client uses the SDK default.
func WithHTTPClient(client HTTPDoer) InfoOption {
	return func(c *InfoClient) { c.httpClient = client }
}

// WithResponseLimit changes the maximum successful JSON response size.
func WithResponseLimit(limit int64) InfoOption {
	return func(c *InfoClient) {
		if limit > 0 {
			c.responseLimit = limit
		}
	}
}

// DedicatedInfoURL returns the configured HTTP(S) endpoint with surrounding whitespace removed.
// Validation errors omit the input because any part of the URL may carry credentials.
func DedicatedInfoURL(raw string) (string, error) {
	endpoint := strings.TrimSpace(raw)
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("must be an absolute HTTP or HTTPS URL")
	}
	return endpoint, nil
}

// IsNativeInfoHost reports whether a hostname belongs to a public Hyperliquid API.
func IsNativeInfoHost(hostname string) bool {
	host := strings.ToLower(strings.TrimSuffix(hostname, "."))
	return host == "api.hyperliquid.xyz" || host == "api.hyperliquid-testnet.xyz"
}

// NewDedicatedInfoClient uses the caller's endpoint, including a public venue URL.
func NewDedicatedInfoClient(raw string, opts ...InfoOption) (*InfoClient, error) {
	endpoint, err := DedicatedInfoURL(raw)
	if err != nil {
		return nil, fmt.Errorf("hyperliquid info endpoint %w", err)
	}
	return newInfoClient(endpoint, opts...), nil
}

// NewPublicInfoClient selects Hyperliquid's public mainnet /info endpoint.
func NewPublicInfoClient(opts ...InfoOption) *InfoClient {
	return newInfoClient(MainnetInfoURL, opts...)
}

func newInfoClient(endpoint string, opts ...InfoOption) *InfoClient {
	// Only these exact public URLs are known to contain no credentials. A
	// private gateway may use any part of the URL for authentication.
	c := &InfoClient{
		endpoint:      endpoint,
		responseLimit: 4 << 20,
		private:       endpoint != MainnetInfoURL && endpoint != MainnetL1ExplorerURL,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	if c.httpClient == nil {
		c.httpClient = &http.Client{Timeout: 5 * time.Second}
	}
	if httpClient, ok := c.httpClient.(*http.Client); ok && c.private {
		single := *httpClient
		single.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		c.httpClient = &single
	}
	return c
}

// Private gateways and custom transports can echo full URLs or bare credentials
// in failures. Keep the request phase and cancellation semantics across the boundary.
func (c *InfoClient) failure(kind ErrorKind, phase string, cause error) error {
	if c.private {
		switch {
		case errors.Is(cause, context.DeadlineExceeded):
			cause = context.DeadlineExceeded
		case errors.Is(cause, context.Canceled):
			cause = context.Canceled
		default:
			return &RequestError{Kind: kind, Err: errors.New(phase)}
		}
	}
	return &RequestError{Kind: kind, Err: fmt.Errorf("%s: %w", phase, cause)}
}

// Post sends one info request and decodes exactly one bounded JSON response.
// Budget reservation, pacing, source selection and fallback belong to callers.
func (c *InfoClient) Post(ctx context.Context, payload, out any) (Response, error) {
	var result Response
	if c == nil || c.httpClient == nil {
		return result, &RequestError{Kind: ErrorRequest, Err: errors.New("hyperliquid: info client is not configured")}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return result, c.failure(ErrorEncode, "hyperliquid: request encoding failed", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return result, c.failure(ErrorRequest, "hyperliquid: request construction failed", err)
	}
	req.Header.Set("Content-Type", "application/json")
	result.Dispatched = true
	resp, err := c.httpClient.Do(req)
	if err != nil {
		// The shared HTTP transport returns non-2xx statuses as errors. Keep
		// their status and discard the attached body for private gateways.
		if status, _, ok := http_client.ResponseStatus(err); ok && c.private {
			result.StatusCode = status
			if status == http.StatusTooManyRequests {
				return result, fmt.Errorf("%w: status %d", ErrRateLimited, status)
			}
			return result, &HTTPError{StatusCode: status}
		}
		return result, c.failure(ErrorTransport, "hyperliquid: info request failed", err)
	}
	defer resp.Body.Close()
	result.StatusCode = resp.StatusCode
	result.Date = resp.Header.Get("Date")
	if resp.StatusCode == http.StatusTooManyRequests {
		return result, ErrRateLimited
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		if c.private {
			return result, &HTTPError{StatusCode: resp.StatusCode}
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 512))
		if readErr != nil {
			return result, &HTTPError{StatusCode: resp.StatusCode}
		}
		return result, &HTTPError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(raw))}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, c.responseLimit+1))
	if err != nil {
		return result, c.failure(ErrorDecode, "hyperliquid: reading info response", err)
	}
	if int64(len(raw)) > c.responseLimit {
		return result, &RequestError{Kind: ErrorDecode, Err: fmt.Errorf("hyperliquid: response exceeds %d bytes", c.responseLimit)}
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return result, c.failure(ErrorDecode, "hyperliquid: response decoding failed", err)
	}
	return result, nil
}

// read sends one typed request and wraps failures with its type.
func read[T any](ctx context.Context, c *InfoClient, request InfoRequest) (T, error) {
	var out T
	if _, err := c.Post(ctx, request, &out); err != nil {
		return out, fmt.Errorf("hyperliquid: %s: %w", request.Type, err)
	}
	return out, nil
}

func readPtr[T any](ctx context.Context, c *InfoClient, request InfoRequest) (*T, error) {
	out, err := read[T](ctx, c, request)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ClearinghouseState reads native perp account state.
func (c *InfoClient) ClearinghouseState(ctx context.Context, user common.Address) (*PerpState, error) {
	return c.DexClearinghouseState(ctx, user, "")
}

// DexClearinghouseState reads perp account state on a builder-deployed exchange.
func (c *InfoClient) DexClearinghouseState(ctx context.Context, user common.Address, dex string) (*PerpState, error) {
	return readPtr[PerpState](ctx, c, ClearinghouseStateRequest(user, dex))
}

func (c *InfoClient) SpotClearinghouseState(ctx context.Context, user common.Address) (*SpotState, error) {
	return readPtr[SpotState](ctx, c, SpotClearinghouseStateRequest(user))
}

// SpotClearinghouseStateWithMaintenance reads spot balances and maintenance
// headroom together, preserving missing balance token indices.
func (c *InfoClient) SpotClearinghouseStateWithMaintenance(ctx context.Context, user common.Address) (*SpotStateWithMaintenance, error) {
	return readPtr[SpotStateWithMaintenance](ctx, c, SpotClearinghouseStateRequest(user))
}

// UserAbstraction reads the venue's account mode verbatim.
func (c *InfoClient) UserAbstraction(ctx context.Context, user common.Address) (string, error) {
	return read[string](ctx, c, UserAbstractionRequest(user))
}

// PreTransferCheck reads the venue's fee and status for a source and recipient.
func (c *InfoClient) PreTransferCheck(ctx context.Context, source, recipient common.Address) (*TransferCheck, error) {
	return readPtr[TransferCheck](ctx, c, PreTransferCheckRequest(source, recipient))
}

func (c *InfoClient) ExtraAgents(ctx context.Context, user common.Address) ([]ExtraAgent, error) {
	return read[[]ExtraAgent](ctx, c, ExtraAgentsRequest(user))
}

// RawExtraAgents preserves each address exactly as returned by the venue.
func (c *InfoClient) RawExtraAgents(ctx context.Context, user common.Address) ([]RawExtraAgent, error) {
	return read[[]RawExtraAgent](ctx, c, ExtraAgentsRequest(user))
}

// PerpMeta returns native market metadata without filtering markets.
func (c *InfoClient) PerpMeta(ctx context.Context) (*PerpMeta, error) {
	return readPtr[PerpMeta](ctx, c, PerpMetaRequest())
}

// PerpMetaAndAssetCtxs returns an exchange's markets and their index-aligned live contexts,
// including delisted slots. The empty dex is the native perp exchange.
func (c *InfoClient) PerpMetaAndAssetCtxs(ctx context.Context, dex string) (*PerpMeta, []PerpAssetCtx, error) {
	raw, err := read[[]json.RawMessage](ctx, c, PerpMetaAndAssetCtxsRequest(dex))
	if err != nil {
		return nil, nil, err
	}
	return DecodePerpMetaAndAssetCtxs(raw)
}

// PerpCategories returns the venue's published category for each market, verbatim and in
// response order. Mapping labels to application categories belongs to callers.
func (c *InfoClient) PerpCategories(ctx context.Context) ([]PerpCategory, error) {
	return read[[]PerpCategory](ctx, c, PerpCategoriesRequest())
}

func (c *InfoClient) UserRateLimit(ctx context.Context, user common.Address) (*UserRateLimit, error) {
	return readPtr[UserRateLimit](ctx, c, UserRateLimitRequest(user))
}

// MaxBuilderFee reads the account's approved fee for builder in tenths of a basis point.
func (c *InfoClient) MaxBuilderFee(ctx context.Context, user, builder common.Address) (MaxBuilderFeeRate, error) {
	return read[MaxBuilderFeeRate](ctx, c, MaxBuilderFeeRequest(user, builder))
}

// OrderStatus reads one order by numeric order ID or client order ID string.
// Absence, expiry and approval policy belong to the consuming application.
func (c *InfoClient) OrderStatus(ctx context.Context, user common.Address, oid any) (*OrderStatusResponse, error) {
	return readPtr[OrderStatusResponse](ctx, c, OrderStatusRequest(user, oid))
}

// UserFills returns the account's most recent unaggregated fills.
func (c *InfoClient) UserFills(ctx context.Context, user common.Address) ([]UserFill, error) {
	return read[[]UserFill](ctx, c, UserFillsRequest(user))
}

// UserFillsByTime reads one raw page. Completeness and fill aggregation belong to the caller.
func (c *InfoClient) UserFillsByTime(ctx context.Context, user common.Address, startTime int64, endTime *int64) ([]UserFill, error) {
	return read[[]UserFill](ctx, c, UserFillsByTimeRequest(user, startTime, endTime))
}

func (c *InfoClient) NonFundingLedgerUpdates(ctx context.Context, user common.Address, startTime int64) ([]LedgerUpdate, error) {
	return c.NonFundingLedgerUpdatesPage(ctx, user, startTime, nil)
}

// NonFundingLedgerPageSize is the most rows one userNonFundingLedgerUpdates
// response returns, oldest first from startTime. Measured on mainnet in
// December 2026; the info docs' generic 500-row limit does not apply.
const NonFundingLedgerPageSize = 2000

// NonFundingLedgerUpdatesPage reads exactly one raw provider page. endTime is
// optional; hashless entries, order and repeated rows remain untouched.
// Pagination, deduplication and execution-evidence validation belong to callers.
func (c *InfoClient) NonFundingLedgerUpdatesPage(ctx context.Context, user common.Address, startTime int64, endTime *int64) ([]LedgerUpdate, error) {
	return read[[]LedgerUpdate](ctx, c, NonFundingLedgerUpdatesRequest(user, startTime, endTime))
}

// SpotMeta returns every spot token and market the venue lists.
func (c *InfoClient) SpotMeta(ctx context.Context) (*SpotMeta, error) {
	return readPtr[SpotMeta](ctx, c, SpotMetaRequest())
}

func (c *InfoClient) SpotMetaAndAssetCtxs(ctx context.Context) (*SpotMeta, []SpotAssetCtx, error) {
	raw, err := read[[]json.RawMessage](ctx, c, SpotMetaAndAssetCtxsRequest())
	if err != nil {
		return nil, nil, err
	}
	return DecodeSpotMetaAndAssetCtxs(raw)
}

// DecodeSpotMetaAndAssetCtxs decodes the two-part provider response without
// applying pricing, cache or supported-token policy.
func DecodeSpotMetaAndAssetCtxs(raw []json.RawMessage) (*SpotMeta, []SpotAssetCtx, error) {
	return decodeMetaAndContexts[SpotMeta, SpotAssetCtx](InfoSpotMetaAndAssetCtxs, raw)
}

// DecodePerpMetaAndAssetCtxs decodes the two-part provider response without applying market
// eligibility, precision or pricing policy. Contexts align with the universe by index.
func DecodePerpMetaAndAssetCtxs(raw []json.RawMessage) (*PerpMeta, []PerpAssetCtx, error) {
	return decodeMetaAndContexts[PerpMeta, PerpAssetCtx](InfoPerpMetaAndAssetCtxs, raw)
}

func decodeMetaAndContexts[M, C any](kind string, raw []json.RawMessage) (*M, []C, error) {
	if len(raw) != 2 {
		return nil, nil, fmt.Errorf("hyperliquid: %s returned %d elements, want 2", kind, len(raw))
	}
	var meta M
	if err := json.Unmarshal(raw[0], &meta); err != nil {
		return nil, nil, fmt.Errorf("hyperliquid: decoding %s metadata: %w", kind, err)
	}
	var contexts []C
	if err := json.Unmarshal(raw[1], &contexts); err != nil {
		return nil, nil, fmt.Errorf("hyperliquid: decoding %s asset contexts: %w", kind, err)
	}
	return &meta, contexts, nil
}
