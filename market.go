package kraken

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/UnipayFI/go-kraken/common"
	"github.com/UnipayFI/go-kraken/request"
	"github.com/shopspring/decimal"
)

// ---------------------------------------------------------------------------
// Positional-array (tuple) helpers
//
// Kraken returns candles, order-book levels, trades, spreads, fee tiers and the
// ticker sub-fields as fixed-position JSON arrays of mixed string/number types.
// decodeColumns / encodeColumns convert between such an array and a set of named
// destination pointers, decoding each element through the global codec so that
// decimal.Decimal (string-or-number) fields parse uniformly. A column has no
// struct tag to declare `format:unix`, so time.Time columns go through
// common.UnmarshalUnixTime / common.MarshalUnixTime instead.
// ---------------------------------------------------------------------------

func decodeColumns(data []byte, want int, dst ...any) error {
	var row []jsontext.Value
	if err := common.JSONUnmarshal(data, &row); err != nil {
		return err
	}
	if len(row) != want {
		return fmt.Errorf("kraken: tuple has %d columns, want %d", len(row), want)
	}
	for i, d := range dst {
		var err error
		if t, ok := d.(*time.Time); ok {
			err = common.UnmarshalUnixTime(row[i], t)
		} else {
			err = common.JSONUnmarshal(row[i], d)
		}
		if err != nil {
			return fmt.Errorf("kraken: tuple column %d: %w", i, err)
		}
	}
	return nil
}

func encodeColumns(cols ...any) ([]byte, error) {
	for i, c := range cols {
		if t, ok := c.(time.Time); ok {
			cols[i] = common.MarshalUnixTime(t)
		}
	}
	return common.JSONMarshal(cols)
}

// splitResultLast separates Kraken's "{<pair>: <payload>, \"last\": <cursor>}"
// envelope into the single pair key, its raw payload, and the raw "last" cursor.
func splitResultLast(data []byte) (pair string, payload, last jsontext.Value, err error) {
	var obj map[string]jsontext.Value
	if err = common.JSONUnmarshal(data, &obj); err != nil {
		return "", nil, nil, err
	}
	for k, v := range obj {
		if k == "last" {
			last = v
			continue
		}
		pair = k
		payload = v
	}
	return pair, payload, last, nil
}

// ===========================================================================
// 1. Get Server Time -- GET /0/public/Time
// ===========================================================================

// GetServerTimeService returns Kraken's current server time. Useful as an
// unauthenticated connectivity/latency probe.
type GetServerTimeService struct {
	c *Client
}

func (c *Client) NewGetServerTimeService() *GetServerTimeService {
	return &GetServerTimeService{c: c}
}

func (s *GetServerTimeService) Do(ctx context.Context) (*ServerTime, error) {
	return request.Do[ServerTime](request.Get(ctx, s.c, "/0/public/Time"))
}

// ServerTime is the GET /0/public/Time payload.
type ServerTime struct {
	UnixTime time.Time `json:"unixtime,format:unix"` // server time as unix seconds
	RFC1123  string    `json:"rfc1123"`              // server time as an RFC 1123 string
}

// ===========================================================================
// 2. Get System Status -- GET /0/public/SystemStatus
// ===========================================================================

// GetSystemStatusService returns the current trading-system status (online,
// maintenance, cancel_only, post_only).
type GetSystemStatusService struct {
	c *Client
}

func (c *Client) NewGetSystemStatusService() *GetSystemStatusService {
	return &GetSystemStatusService{c: c}
}

func (s *GetSystemStatusService) Do(ctx context.Context) (*SystemStatus, error) {
	return request.Do[SystemStatus](request.Get(ctx, s.c, "/0/public/SystemStatus"))
}

// SystemStatus is the GET /0/public/SystemStatus payload.
type SystemStatus struct {
	Status              string              `json:"status"`                   // online | maintenance | cancel_only | post_only
	Timestamp           time.Time           `json:"timestamp,format:RFC3339"` // RFC3339 time the status was last updated
	UpcomingMaintenance []MaintenanceEvent  `json:"upcoming_maintenance"`     // scheduled events within the next 72h, earliest first; empty or absent when no advisory is active
	Emergency           []EmergencyAdvisory `json:"emergency"`                // unresolved incidents; empty or absent when no advisory is active
}

// MaintenanceEvent is one scheduled-maintenance advisory, shared by
// SystemStatus.UpcomingMaintenance and MaintenanceSchedule.Events. Advisories
// are additive: SystemStatus.Status keeps being driven by the trading engine,
// an advisory only explains why a state is happening or coming.
type MaintenanceEvent struct {
	EventID           int64     `json:"event_id"`                          // event identifier, stable across phase transitions
	Title             string    `json:"title"`                             // human-readable title from the status page
	ExpectedStartUTC  time.Time `json:"expected_start_utc,format:RFC3339"` // maintenance window start
	ExpectedEndUTC    time.Time `json:"expected_end_utc,format:RFC3339"`   // maintenance window end
	TimeToStartSec    int64     `json:"time_to_start_s"`                   // time until the window starts (seconds), evaluated when the response is served; responses are cacheable, so derive live countdowns from ExpectedStartUTC instead
	Phase             string    `json:"phase"`                             // announced | reminder_24h | approaching_30m | imminent_5m | final_warning_30s, derived from the time remaining (absent on MaintenanceSchedule events beyond the active advisory window)
	AffectedServices  []string  `json:"affected_services"`                 // spot_ws, spot_rest, spot_fix, spot_trading, futures_ws, futures_rest, futures_fix, futures_trading, all
	OrderSubmission   string    `json:"order_submission"`                  // allowed | discouraged | blocked (absent on MaintenanceSchedule events beyond the active advisory window)
	RecommendedAction string    `json:"recommended_action"`                // continue | reduce_activity | cancel_open_orders | stop_new_orders (absent on MaintenanceSchedule events beyond the active advisory window)
	CancelBeforeUTC   time.Time `json:"cancel_before_utc,format:RFC3339"`  // ExpectedStartUTC minus 5 minutes while the event is scheduled, zero otherwise
	SourceURL         string    `json:"source_url"`                        // status page permalink
}

// EmergencyAdvisory is one unresolved-incident advisory from
// SystemStatus.Emergency. It relays the status page incident state 1:1 and is
// cleared once the incident resolves. It carries no order guidance -- derive
// that from IncidentStatus, NextSteps and SystemStatus.Status.
type EmergencyAdvisory struct {
	EventID          int64              `json:"event_id"`                          // incident identifier
	Title            string             `json:"title"`                             // human-readable title from the status page
	IncidentStatus   string             `json:"incident_status"`                   // investigating | identified | monitoring
	Impact           string             `json:"impact"`                            // none | minor | major | critical
	AffectedServices []string           `json:"affected_services"`                 // affected surfaces, same tokens as MaintenanceEvent.AffectedServices
	StartedAtUTC     time.Time          `json:"started_at_utc,format:RFC3339Nano"` // incident start
	NextSteps        []AdvisoryNextStep `json:"next_steps"`                        // forecast actions, earliest first; empty when no forecast has been published
	SourceURL        string             `json:"source_url"`                        // status page permalink
}

// AdvisoryNextStep is one forecast operational action in
// EmergencyAdvisory.NextSteps.
type AdvisoryNextStep struct {
	AppliesTo     []string  `json:"applies_to"`                     // affected surfaces this step applies to
	Type          string    `json:"type"`                           // expected_restart | expected_cancel_only | expected_post_only | expected_online
	ExpectedAtUTC time.Time `json:"expected_at_utc,format:RFC3339"` // forecast time for the action
}

// ===========================================================================
// 3. Get Asset Info -- GET /0/public/Assets
// ===========================================================================

// GetAssetInfoService returns information about the assets available for
// trading and funding, keyed by Kraken asset name (e.g. "XXBT", "ZUSD").
// Since 2026-11-24, tokenized-asset SPV entries (e.g. "AAPLSPV") use SPV names
// in AltName rather than the rebased "x" names (e.g. "AAPLx"); rebased "x"
// entries are unchanged.
type GetAssetInfoService struct {
	c      *Client
	params map[string]string
}

func (c *Client) NewGetAssetInfoService() *GetAssetInfoService {
	return &GetAssetInfoService{c: c, params: map[string]string{}}
}

// SetAsset filters to specific assets (comma-separated, e.g. "XBT,ETH").
// Since 2026-12-08, filtering by a tokenized asset's SPV name (e.g. "AAPLSPV")
// returns the SPV entry (with AltName "AAPLSPV" and no TokenMultiplier) rather
// than the rebased "x" entry, and passing both names (e.g. "AAPLSPV", "AAPLx")
// returns both entries. Filter by the "x" name to get the rebased entry or
// TokenMultiplier.
func (s *GetAssetInfoService) SetAsset(assets ...string) *GetAssetInfoService {
	s.params["asset"] = strings.Join(assets, ",")
	return s
}

// SetAssetClass filters by asset class (default "currency").
func (s *GetAssetInfoService) SetAssetClass(aclass string) *GetAssetInfoService {
	s.params["aclass"] = aclass
	return s
}

// SetIncludeSPV controls whether tokenized-asset SPV entries (e.g. "AAPLSPV")
// are included in full listings (default true). Pass false to leave them out
// while still returning rebased "x" entries (e.g. "AAPLx"). Ignored when
// filtering with SetAsset.
func (s *GetAssetInfoService) SetIncludeSPV(include bool) *GetAssetInfoService {
	s.params["include_spv"] = formatBool(include)
	return s
}

func (s *GetAssetInfoService) Do(ctx context.Context) (map[string]Asset, error) {
	resp, err := request.Do[map[string]Asset](request.Get(ctx, s.c, "/0/public/Assets", s.params))
	if err != nil {
		return nil, err
	}
	return *resp, nil
}

// Asset describes one tradable/fundable asset.
type Asset struct {
	AssetClass                   string          `json:"aclass"`                           // asset class, usually "currency"
	AltName                      string          `json:"altname"`                          // alternate (common) name, e.g. "XBT"
	Decimals                     int             `json:"decimals"`                         // scaling decimal places for record keeping
	DisplayDecimals              int             `json:"display_decimals"`                 // scaling decimal places for display
	CollateralValue              decimal.Decimal `json:"collateral_value"`                 // valuation as margin collateral (if applicable)
	MarginRate                   decimal.Decimal `json:"margin_rate"`                      // margin rate (if applicable)
	MaxCollateralBalanceUSDValue decimal.Decimal `json:"max_collateral_balance_usd_value"` // maximum USD value eligible as margin collateral (if applicable)
	TokenMultiplier              decimal.Decimal `json:"token_multiplier"`                 // rebase multiplier for rebased "x" tokenized assets (absent on SPV entries)
	Status                       string          `json:"status"`                           // asset status: enabled, deposit_only, withdrawal_only, funding_temporarily_disabled
}

// ===========================================================================
// 4. Get Tradable Asset Pairs -- GET /0/public/AssetPairs
// ===========================================================================

// AssetPairsInfo selects which subset of fields AssetPairs returns.
type AssetPairsInfo string

const (
	AssetPairsInfoAll      AssetPairsInfo = "info"
	AssetPairsInfoLeverage AssetPairsInfo = "leverage"
	// AssetPairsInfoFees is still accepted, but the fee arrays it selects have
	// carried no data since 2026-09-08; use GetTradeVolume instead.
	AssetPairsInfoFees   AssetPairsInfo = "fees"
	AssetPairsInfoMargin AssetPairsInfo = "margin"
)

// GetTradableAssetPairsService returns tradable asset pair info, keyed by
// Kraken pair name (e.g. "XXBTZUSD"). Since 2026-11-24, tokenized-asset SPV
// pair entries (e.g. "AAPLSPVUSD") use SPV names in AltName ("AAPLSPVUSD"),
// WSName ("AAPLSPV/USD") and Base ("AAPLSPV") rather than the rebased "x"
// names; rebased "x" entries are unchanged.
type GetTradableAssetPairsService struct {
	c      *Client
	params map[string]string
}

func (c *Client) NewGetTradableAssetPairsService() *GetTradableAssetPairsService {
	return &GetTradableAssetPairsService{c: c, params: map[string]string{}}
}

// SetPair filters to specific pairs (comma-separated, e.g. "XBTUSD,ETHUSD").
// Since 2026-12-08, filtering by a tokenized asset's SPV pair name (e.g.
// "AAPLSPVUSD") returns the SPV pair entry (AltName "AAPLSPVUSD", WSName
// "AAPLSPV/USD", Base "AAPLSPV") rather than the rebased "x" pair, and passing
// both names (e.g. "AAPLSPVUSD", "AAPLxUSD") returns both entries.
func (s *GetTradableAssetPairsService) SetPair(pairs ...string) *GetTradableAssetPairsService {
	s.params["pair"] = strings.Join(pairs, ",")
	return s
}

// SetAssetClassBase filters by base asset class (default "currency"; use
// "tokenized_asset" for xStocks).
func (s *GetTradableAssetPairsService) SetAssetClassBase(aclass string) *GetTradableAssetPairsService {
	s.params["aclass_base"] = aclass
	return s
}

// SetInfo selects the field subset to return (default AssetPairsInfoAll).
func (s *GetTradableAssetPairsService) SetInfo(info AssetPairsInfo) *GetTradableAssetPairsService {
	s.params["info"] = string(info)
	return s
}

// SetCountryCode filters to pairs tradable from the given ISO 3166-1 alpha-2
// (optionally region-suffixed) country code.
func (s *GetTradableAssetPairsService) SetCountryCode(code string) *GetTradableAssetPairsService {
	s.params["country_code"] = code
	return s
}

// SetIncludeSPV controls whether tokenized-asset SPV pair entries (e.g.
// "AAPLSPVUSD") are included in full listings (default true). Pass false to
// leave them out while still returning rebased "x" entries (e.g. "AAPLxUSD").
// Ignored when filtering with SetPair.
func (s *GetTradableAssetPairsService) SetIncludeSPV(include bool) *GetTradableAssetPairsService {
	s.params["include_spv"] = formatBool(include)
	return s
}

func (s *GetTradableAssetPairsService) Do(ctx context.Context) (map[string]AssetPair, error) {
	resp, err := request.Do[map[string]AssetPair](request.Get(ctx, s.c, "/0/public/AssetPairs", s.params))
	if err != nil {
		return nil, err
	}
	return *resp, nil
}

// AssetPair describes one tradable asset pair.
type AssetPair struct {
	AltName            string          `json:"altname"`              // alternate pair name
	WSName             string          `json:"wsname"`               // WebSocket pair name (if available)
	AssetClassBase     string          `json:"aclass_base"`          // asset class of base component
	Base               string          `json:"base"`                 // asset id of base component
	AssetClassQuote    string          `json:"aclass_quote"`         // asset class of quote component
	Quote              string          `json:"quote"`                // asset id of quote component
	Lot                string          `json:"lot"`                  // volume lot size
	CostDecimals       int             `json:"cost_decimals"`        // scaling decimals for cost
	PairDecimals       int             `json:"pair_decimals"`        // scaling decimals for pair price
	LotDecimals        int             `json:"lot_decimals"`         // scaling decimals for volume
	LotMultiplier      int             `json:"lot_multiplier"`       // amount to multiply lot volume by to get currency volume
	LeverageBuy        []int           `json:"leverage_buy"`         // array of leverage amounts available when buying
	LeverageSell       []int           `json:"leverage_sell"`        // array of leverage amounts available when selling
	Fees               []FeeTier       `json:"fees"`                 // DEPRECATED since 2026-09-08: always empty; use GetTradeVolume
	FeesMaker          []FeeTier       `json:"fees_maker"`           // DEPRECATED since 2026-09-08: always empty; use GetTradeVolume
	FeeVolumeCurrency  string          `json:"fee_volume_currency"`  // volume discount currency
	MarginCall         int             `json:"margin_call"`          // margin call level
	MarginStop         int             `json:"margin_stop"`          // stop-out / liquidation margin level
	OrderMin           decimal.Decimal `json:"ordermin"`             // minimum order size (in base currency)
	CostMin            decimal.Decimal `json:"costmin"`              // minimum order cost (in quote currency)
	TickSize           decimal.Decimal `json:"tick_size"`            // minimum price increment
	Status             string          `json:"status"`               // online | cancel_only | post_only | limit_only | reduce_only
	LongPositionLimit  int             `json:"long_position_limit"`  // maximum long margin position size (in base currency)
	ShortPositionLimit int             `json:"short_position_limit"` // maximum short margin position size (in base currency)
	ExecutionVenue     string          `json:"execution_venue"`      // execution venue, e.g. "international"
}

// FeeTier is one [volume, percent] row of a fee schedule.
type FeeTier struct {
	Volume  decimal.Decimal // 30-day volume threshold (quote currency)
	Percent decimal.Decimal // fee percentage at or above that volume
}

func (f *FeeTier) UnmarshalJSON(data []byte) error {
	return decodeColumns(data, 2, &f.Volume, &f.Percent)
}

func (f FeeTier) MarshalJSON() ([]byte, error) {
	return encodeColumns(f.Volume, f.Percent)
}

// ===========================================================================
// 5. Get Ticker Information -- GET /0/public/Ticker
// ===========================================================================

// GetTickerService returns 24h ticker data, keyed by Kraken pair name. Note the
// values are calculated within the last 24 hours.
type GetTickerService struct {
	c      *Client
	params map[string]string
}

func (c *Client) NewGetTickerService() *GetTickerService {
	return &GetTickerService{c: c, params: map[string]string{}}
}

// SetPair filters to specific pairs (comma-separated). When omitted, ticker for
// all pairs is returned.
func (s *GetTickerService) SetPair(pairs ...string) *GetTickerService {
	s.params["pair"] = strings.Join(pairs, ",")
	return s
}

func (s *GetTickerService) Do(ctx context.Context) (map[string]Ticker, error) {
	resp, err := request.Do[map[string]Ticker](request.Get(ctx, s.c, "/0/public/Ticker", s.params))
	if err != nil {
		return nil, err
	}
	return *resp, nil
}

// Ticker is one pair's 24h ticker snapshot.
type Ticker struct {
	Ask       TickerLevel       `json:"a"` // ask [price, wholeLotVolume, lotVolume]
	Bid       TickerLevel       `json:"b"` // bid [price, wholeLotVolume, lotVolume]
	Last      TickerLastTrade   `json:"c"` // last trade closed [price, lotVolume]
	Volume    TickerWindow      `json:"v"` // volume [today, last24Hours]
	VWAP      TickerWindow      `json:"p"` // volume weighted average price [today, last24Hours]
	Trades    TickerCountWindow `json:"t"` // number of trades [today, last24Hours]
	Low       TickerWindow      `json:"l"` // low [today, last24Hours]
	High      TickerWindow      `json:"h"` // high [today, last24Hours]
	OpenPrice decimal.Decimal   `json:"o"` // today's opening price
}

// TickerLevel is an ask/bid level: [price, wholeLotVolume, lotVolume].
type TickerLevel struct {
	Price          decimal.Decimal
	WholeLotVolume decimal.Decimal
	LotVolume      decimal.Decimal
}

func (t *TickerLevel) UnmarshalJSON(data []byte) error {
	return decodeColumns(data, 3, &t.Price, &t.WholeLotVolume, &t.LotVolume)
}

func (t TickerLevel) MarshalJSON() ([]byte, error) {
	return encodeColumns(t.Price, t.WholeLotVolume, t.LotVolume)
}

// TickerLastTrade is the last-trade-closed level: [price, lotVolume].
type TickerLastTrade struct {
	Price     decimal.Decimal
	LotVolume decimal.Decimal
}

func (t *TickerLastTrade) UnmarshalJSON(data []byte) error {
	return decodeColumns(data, 2, &t.Price, &t.LotVolume)
}

func (t TickerLastTrade) MarshalJSON() ([]byte, error) {
	return encodeColumns(t.Price, t.LotVolume)
}

// TickerWindow holds a [today, last24Hours] pair of decimal values.
type TickerWindow struct {
	Today       decimal.Decimal
	Last24Hours decimal.Decimal
}

func (t *TickerWindow) UnmarshalJSON(data []byte) error {
	return decodeColumns(data, 2, &t.Today, &t.Last24Hours)
}

func (t TickerWindow) MarshalJSON() ([]byte, error) {
	return encodeColumns(t.Today, t.Last24Hours)
}

// TickerCountWindow holds a [today, last24Hours] pair of trade counts.
type TickerCountWindow struct {
	Today       int64
	Last24Hours int64
}

func (t *TickerCountWindow) UnmarshalJSON(data []byte) error {
	return decodeColumns(data, 2, &t.Today, &t.Last24Hours)
}

func (t TickerCountWindow) MarshalJSON() ([]byte, error) {
	return encodeColumns(t.Today, t.Last24Hours)
}

// ===========================================================================
// 6. Get OHLC Data -- GET /0/public/OHLC
// ===========================================================================

// Interval is an OHLC candle interval in minutes.
type Interval int

const (
	Interval1m  Interval = 1
	Interval5m  Interval = 5
	Interval15m Interval = 15
	Interval30m Interval = 30
	Interval1h  Interval = 60
	Interval4h  Interval = 240
	Interval1d  Interval = 1440
	Interval1w  Interval = 10080
	Interval15d Interval = 21600
)

// GetOHLCDataService returns OHLC candle data for a pair, plus a cursor (Last)
// to fetch incremental updates via SetSince.
type GetOHLCDataService struct {
	c      *Client
	params map[string]string
}

func (c *Client) NewGetOHLCDataService(pair string) *GetOHLCDataService {
	return &GetOHLCDataService{c: c, params: map[string]string{"pair": pair}}
}

// SetInterval sets the candle interval (default Interval1m).
func (s *GetOHLCDataService) SetInterval(interval Interval) *GetOHLCDataService {
	s.params["interval"] = strconv.Itoa(int(interval))
	return s
}

// SetSince returns only committed candles at or after t (use a prior result's
// Last for incremental polling).
func (s *GetOHLCDataService) SetSince(t time.Time) *GetOHLCDataService {
	s.params["since"] = strconv.FormatInt(t.Unix(), 10)
	return s
}

func (s *GetOHLCDataService) Do(ctx context.Context) (*OHLCResult, error) {
	return request.Do[OHLCResult](request.Get(ctx, s.c, "/0/public/OHLC", s.params))
}

// OHLCResult holds the candles for one pair plus the pagination cursor.
type OHLCResult struct {
	Pair    string    // Kraken pair name the candles belong to
	Candles []Candle  // committed candles, oldest first
	Last    time.Time // cursor: id of the last candle, pass to SetSince to poll
}

func (r *OHLCResult) UnmarshalJSON(data []byte) error {
	pair, payload, last, err := splitResultLast(data)
	if err != nil {
		return err
	}
	r.Pair = pair
	if len(last) > 0 {
		if err := common.UnmarshalUnixTime(last, &r.Last); err != nil {
			return err
		}
	}
	if len(payload) > 0 {
		return common.JSONUnmarshal(payload, &r.Candles)
	}
	return nil
}

func (r OHLCResult) MarshalJSON() ([]byte, error) {
	return common.JSONMarshal(map[string]any{r.Pair: r.Candles, "last": common.MarshalUnixTime(r.Last)})
}

// Candle is one OHLC row: [time, open, high, low, close, vwap, volume, count].
type Candle struct {
	Time   time.Time       // candle start time
	Open   decimal.Decimal // opening price
	High   decimal.Decimal // highest price
	Low    decimal.Decimal // lowest price
	Close  decimal.Decimal // closing price
	VWAP   decimal.Decimal // volume weighted average price
	Volume decimal.Decimal // traded volume
	Count  int64           // number of trades
}

func (k *Candle) UnmarshalJSON(data []byte) error {
	return decodeColumns(data, 8, &k.Time, &k.Open, &k.High, &k.Low, &k.Close, &k.VWAP, &k.Volume, &k.Count)
}

func (k Candle) MarshalJSON() ([]byte, error) {
	return encodeColumns(k.Time, k.Open, k.High, k.Low, k.Close, k.VWAP, k.Volume, k.Count)
}

// ===========================================================================
// 7. Get Order Book -- GET /0/public/Depth
// ===========================================================================

// GetOrderBookService returns the order book (asks and bids) for one pair.
type GetOrderBookService struct {
	c      *Client
	params map[string]string
}

func (c *Client) NewGetOrderBookService(pair string) *GetOrderBookService {
	return &GetOrderBookService{c: c, params: map[string]string{"pair": pair}}
}

// SetCount caps the number of asks/bids returned (1-500, default 100).
func (s *GetOrderBookService) SetCount(count int) *GetOrderBookService {
	s.params["count"] = strconv.Itoa(count)
	return s
}

func (s *GetOrderBookService) Do(ctx context.Context) (*OrderBookResult, error) {
	resp, err := request.Do[map[string]OrderBook](request.Get(ctx, s.c, "/0/public/Depth", s.params))
	if err != nil {
		return nil, err
	}
	for pair, book := range *resp {
		return &OrderBookResult{Pair: pair, Asks: book.Asks, Bids: book.Bids}, nil
	}
	return &OrderBookResult{}, nil
}

// OrderBook is the raw asks/bids object Kraken returns under the pair key.
type OrderBook struct {
	Asks []BookEntry `json:"asks"`
	Bids []BookEntry `json:"bids"`
}

// OrderBookResult is the order book for one pair, flattened with its name.
type OrderBookResult struct {
	Pair string
	Asks []BookEntry
	Bids []BookEntry
}

// BookEntry is one order-book level: [price, volume, timestamp].
type BookEntry struct {
	Price     decimal.Decimal
	Volume    decimal.Decimal
	Timestamp time.Time
}

func (e *BookEntry) UnmarshalJSON(data []byte) error {
	return decodeColumns(data, 3, &e.Price, &e.Volume, &e.Timestamp)
}

func (e BookEntry) MarshalJSON() ([]byte, error) {
	return encodeColumns(e.Price, e.Volume, e.Timestamp)
}

// ===========================================================================
// 8. Get Recent Trades -- GET /0/public/Trades
// ===========================================================================

// GetRecentTradesService returns recent trades for a pair plus a nanosecond
// cursor (Last) to fetch newer trades via SetSince.
type GetRecentTradesService struct {
	c      *Client
	params map[string]string
}

func (c *Client) NewGetRecentTradesService(pair string) *GetRecentTradesService {
	return &GetRecentTradesService{c: c, params: map[string]string{"pair": pair}}
}

// SetSince returns trades after the given cursor (a prior result's Last, a
// nanosecond timestamp string).
func (s *GetRecentTradesService) SetSince(cursor string) *GetRecentTradesService {
	s.params["since"] = cursor
	return s
}

// SetCount caps the number of trades returned (1-1000, default 1000).
func (s *GetRecentTradesService) SetCount(count int) *GetRecentTradesService {
	s.params["count"] = strconv.Itoa(count)
	return s
}

func (s *GetRecentTradesService) Do(ctx context.Context) (*TradesResult, error) {
	return request.Do[TradesResult](request.Get(ctx, s.c, "/0/public/Trades", s.params))
}

// TradesResult holds recent trades for one pair plus the pagination cursor.
type TradesResult struct {
	Pair   string  // Kraken pair name the trades belong to
	Trades []Trade // recent trades, oldest first
	Last   string  // nanosecond cursor; pass to SetSince to fetch newer trades
}

func (r *TradesResult) UnmarshalJSON(data []byte) error {
	pair, payload, last, err := splitResultLast(data)
	if err != nil {
		return err
	}
	r.Pair = pair
	if len(last) > 0 {
		if err := common.JSONUnmarshal(last, &r.Last); err != nil {
			return err
		}
	}
	if len(payload) > 0 {
		return common.JSONUnmarshal(payload, &r.Trades)
	}
	return nil
}

func (r TradesResult) MarshalJSON() ([]byte, error) {
	return common.JSONMarshal(map[string]any{r.Pair: r.Trades, "last": r.Last})
}

// Trade is one public trade: [price, volume, time, side, ordertype, misc, id].
type Trade struct {
	Price     decimal.Decimal // execution price
	Volume    decimal.Decimal // executed volume (base currency)
	Time      time.Time       // execution time
	Side      string          // "b" buy, "s" sell
	OrderType string          // "l" limit, "m" market
	Misc      string          // miscellaneous info
	TradeID   int64           // unique trade id
}

func (t *Trade) UnmarshalJSON(data []byte) error {
	return decodeColumns(data, 7, &t.Price, &t.Volume, &t.Time, &t.Side, &t.OrderType, &t.Misc, &t.TradeID)
}

func (t Trade) MarshalJSON() ([]byte, error) {
	return encodeColumns(t.Price, t.Volume, t.Time, t.Side, t.OrderType, t.Misc, t.TradeID)
}

// ===========================================================================
// 9. Get Recent Spreads -- GET /0/public/Spread
// ===========================================================================

// GetRecentSpreadsService returns recent bid/ask spreads for a pair plus a
// cursor (Last) for incremental polling via SetSince.
type GetRecentSpreadsService struct {
	c      *Client
	params map[string]string
}

func (c *Client) NewGetRecentSpreadsService(pair string) *GetRecentSpreadsService {
	return &GetRecentSpreadsService{c: c, params: map[string]string{"pair": pair}}
}

// SetSince returns spreads at or after t (use a prior result's Last).
func (s *GetRecentSpreadsService) SetSince(t time.Time) *GetRecentSpreadsService {
	s.params["since"] = strconv.FormatInt(t.Unix(), 10)
	return s
}

func (s *GetRecentSpreadsService) Do(ctx context.Context) (*SpreadResult, error) {
	return request.Do[SpreadResult](request.Get(ctx, s.c, "/0/public/Spread", s.params))
}

// SpreadResult holds recent spreads for one pair plus the pagination cursor.
type SpreadResult struct {
	Pair    string    // Kraken pair name the spreads belong to
	Spreads []Spread  // recent spreads, oldest first
	Last    time.Time // cursor; pass to SetSince to poll for newer spreads
}

func (r *SpreadResult) UnmarshalJSON(data []byte) error {
	pair, payload, last, err := splitResultLast(data)
	if err != nil {
		return err
	}
	r.Pair = pair
	if len(last) > 0 {
		if err := common.UnmarshalUnixTime(last, &r.Last); err != nil {
			return err
		}
	}
	if len(payload) > 0 {
		return common.JSONUnmarshal(payload, &r.Spreads)
	}
	return nil
}

func (r SpreadResult) MarshalJSON() ([]byte, error) {
	return common.JSONMarshal(map[string]any{r.Pair: r.Spreads, "last": common.MarshalUnixTime(r.Last)})
}

// Spread is one bid/ask spread sample: [time, bid, ask].
type Spread struct {
	Time time.Time       // sample time
	Bid  decimal.Decimal // best bid price
	Ask  decimal.Decimal // best ask price
}

func (s *Spread) UnmarshalJSON(data []byte) error {
	return decodeColumns(data, 3, &s.Time, &s.Bid, &s.Ask)
}

func (s Spread) MarshalJSON() ([]byte, error) {
	return encodeColumns(s.Time, s.Bid, s.Ask)
}

// ===========================================================================
// 10. Get Grouped Order Book -- GET /0/public/GroupedBook
// ===========================================================================

// GetGroupedOrderBookService returns an order book whose volume is aggregated
// over a configurable tick range ("grouping"), for one pair.
type GetGroupedOrderBookService struct {
	c      *Client
	params map[string]string
}

func (c *Client) NewGetGroupedOrderBookService(pair string) *GetGroupedOrderBookService {
	return &GetGroupedOrderBookService{c: c, params: map[string]string{"pair": pair}}
}

// SetDepth sets the number of price levels per side (10, 25, 100, 250, 1000;
// default 10).
func (s *GetGroupedOrderBookService) SetDepth(depth int) *GetGroupedOrderBookService {
	s.params["depth"] = strconv.Itoa(depth)
	return s
}

// SetGrouping sets the number of ticks aggregated per price level (1, 5, 10, 25,
// 50, 100, 250, 500, 1000; default 1).
func (s *GetGroupedOrderBookService) SetGrouping(grouping int) *GetGroupedOrderBookService {
	s.params["grouping"] = strconv.Itoa(grouping)
	return s
}

func (s *GetGroupedOrderBookService) Do(ctx context.Context) (*GroupedOrderBook, error) {
	return request.Do[GroupedOrderBook](request.Get(ctx, s.c, "/0/public/GroupedBook", s.params))
}

// GroupedOrderBook is the aggregated order book for one pair.
type GroupedOrderBook struct {
	Pair     string         `json:"pair"`     // canonical pair name
	Grouping int            `json:"grouping"` // tick grouping applied
	Asks     []GroupedLevel `json:"asks"`     // aggregated ask levels
	Bids     []GroupedLevel `json:"bids"`     // aggregated bid levels
}

// GroupedLevel is one aggregated price level.
type GroupedLevel struct {
	Price decimal.Decimal `json:"price"` // grouped price level
	Qty   decimal.Decimal `json:"qty"`   // aggregated quantity at the level
}

// ===========================================================================
// 11. Query L3 Order Book -- POST /0/private/Level3 (authenticated)
// ===========================================================================

// QueryL3OrderBookService returns the level-3 (per-order) order book for a pair.
// Despite being market data, it is an authenticated endpoint.
type QueryL3OrderBookService struct {
	c      *Client
	params map[string]string
}

func (c *Client) NewQueryL3OrderBookService(pair string) *QueryL3OrderBookService {
	return &QueryL3OrderBookService{c: c, params: map[string]string{"pair": pair}}
}

// SetCount caps the number of orders returned per side.
func (s *QueryL3OrderBookService) SetCount(count int) *QueryL3OrderBookService {
	s.params["count"] = strconv.Itoa(count)
	return s
}

func (s *QueryL3OrderBookService) Do(ctx context.Context) (*L3OrderBook, error) {
	return request.Do[L3OrderBook](request.Post(ctx, s.c, "/0/private/Level3", s.params).WithSign())
}

// L3OrderBook is the per-order (level 3) order book for one pair.
type L3OrderBook struct {
	Pair string    `json:"pair"` // canonical pair name
	Asks []L3Entry `json:"asks"` // individual ask orders
	Bids []L3Entry `json:"bids"` // individual bid orders
}

// L3Entry is one resting order in the level-3 book.
type L3Entry struct {
	OrderID   string          `json:"order_id"`                  // order identifier
	Price     decimal.Decimal `json:"price"`                     // limit price
	Qty       decimal.Decimal `json:"qty"`                       // remaining quantity
	Timestamp time.Time       `json:"timestamp,format:unixnano"` // order timestamp (UNIX nanoseconds)
}

// ===========================================================================
// 12. Get Maintenance Schedule -- GET /0/public/MaintenanceSchedule
// ===========================================================================

// GetMaintenanceScheduleService returns all scheduled maintenance in the next
// 7 days. Emergency incidents are not scheduled and never appear here; read
// SystemStatus.Emergency for those.
type GetMaintenanceScheduleService struct {
	c *Client
}

func (c *Client) NewGetMaintenanceScheduleService() *GetMaintenanceScheduleService {
	return &GetMaintenanceScheduleService{c: c}
}

func (s *GetMaintenanceScheduleService) Do(ctx context.Context) (*MaintenanceSchedule, error) {
	return request.Do[MaintenanceSchedule](request.Get(ctx, s.c, "/0/public/MaintenanceSchedule"))
}

// MaintenanceSchedule is the GET /0/public/MaintenanceSchedule payload.
type MaintenanceSchedule struct {
	Events []MaintenanceEvent `json:"events"` // scheduled maintenance in the next 7 days, earliest first; absent when nothing is scheduled
}

// ===========================================================================
// 13. Get Instrument Definitions -- PUT /0/public/InstrumentDefinitions
// ===========================================================================

// GetInstrumentDefinitionsService returns static reference data for
// instruments, one page at a time, ordered by instrument_id ascending. It
// currently returns Kraken US Perps instruments; other instruments may be
// added later. Rate-limited per IP (up to 10 requests in a burst, then 1/s);
// refresh at least once a day and cache between refreshes.
type GetInstrumentDefinitionsService struct {
	c    *Client
	body map[string]any
}

func (c *Client) NewGetInstrumentDefinitionsService() *GetInstrumentDefinitionsService {
	return &GetInstrumentDefinitionsService{c: c, body: map[string]any{}}
}

// SetCursor sets the opaque token from the previous page's Cursor.Next. Omit
// it for the first page.
func (s *GetInstrumentDefinitionsService) SetCursor(cursor string) *GetInstrumentDefinitionsService {
	if cursor != "" {
		s.body["cursor"] = cursor
	}
	return s
}

// SetLimit sets the maximum number of instrument definitions in the page
// (1–1000, default 500).
func (s *GetInstrumentDefinitionsService) SetLimit(limit int) *GetInstrumentDefinitionsService {
	s.body["limit"] = limit
	return s
}

// SetInstrumentIDs filters results to the given matching-engine instrument IDs
// (uint64 values as decimal strings, up to 1000 entries). Omit or pass none to
// return all instruments. Send the same IDs on every page.
func (s *GetInstrumentDefinitionsService) SetInstrumentIDs(ids ...string) *GetInstrumentDefinitionsService {
	if len(ids) > 0 {
		s.body["instrument_ids"] = ids
	}
	return s
}

func (s *GetInstrumentDefinitionsService) Do(ctx context.Context) (*InstrumentDefinitionsResult, error) {
	return request.Do[InstrumentDefinitionsResult](request.PutJSON(ctx, s.c, "/0/public/InstrumentDefinitions", s.body))
}

// InstrumentDefinitionsResult is the PUT /0/public/InstrumentDefinitions payload.
type InstrumentDefinitionsResult struct {
	InstrumentDefinitions []InstrumentDefinition `json:"instrument_definitions"` // ordered by instrument_id ascending; a page may hold fewer than limit entries (or none) while Cursor.Next is still set
	Cursor                PageCursor             `json:"cursor"`                 // next page token; Cursor.Next is empty when no further page exists
}

// InstrumentDefinition is the static reference data of one instrument.
// Enumerations (ProductType, MarketSector, ListingStatus, Future.MaturityType)
// and product-specific blocks may gain new values over time.
type InstrumentDefinition struct {
	InstrumentID      string                      `json:"instrument_id"`      // matching engine instrument id (uint64 as string; matches SBE instrumentId)
	Symbol            string                      `json:"symbol"`             // instrument symbol, e.g. "TSLA-PERP"
	Description       string                      `json:"description"`        // human-readable description, e.g. "TSLA Perp"
	ProductType       string                      `json:"product_type"`       // spot | future | option (extensible)
	MarketSector      string                      `json:"market_sector"`      // crypto | equity | fx | tokenized_equity (extensible)
	ListingStatus     string                      `json:"listing_status"`     // listed | delisted (extensible; delisted instruments stay in the response)
	QuoteAsset        InstrumentAsset             `json:"quote_asset"`        // quote asset referenced by the instrument
	TradingParameters InstrumentTradingParameters `json:"trading_parameters"` // trading parameters common to all or most instruments
	Future            *FutureInstrumentDefinition `json:"future"`             // contract terms when ProductType is "future"
}

// InstrumentAsset identifies an asset referenced by an InstrumentDefinition.
type InstrumentAsset struct {
	InstrumentID string `json:"instrument_id"` // matching engine instrument id of the asset (uint64 as string)
	Symbol       string `json:"symbol"`        // asset symbol, e.g. "USD", "TSLA"
}

// InstrumentTradingParameters holds price and quantity decimal scales for an
// instrument.
type InstrumentTradingParameters struct {
	PriceScale    int `json:"price_scale"`    // number of decimal places of prices (0–255)
	QuantityScale int `json:"quantity_scale"` // number of decimal places of order quantities (0–255; 0 means whole units)
}

// FutureInstrumentDefinition holds the contract terms of a future instrument.
type FutureInstrumentDefinition struct {
	MaturityType             string           `json:"maturity_type"`              // expiry cycle, e.g. "perpetual" (extensible)
	ContractSize             decimal.Decimal  `json:"contract_size"`              // quantity of the underlying asset one contract represents
	MinimumTradableContracts decimal.Decimal  `json:"minimum_tradable_contracts"` // size of one Min Tradable Contract in contracts (FIX OrderQty unit, not minimum order size; optional)
	UnderlyingAsset          *InstrumentAsset `json:"underlying_asset"`           // underlying asset tracked by the contract (may be absent)
	TickSize                 decimal.Decimal  `json:"tick_size"`                  // minimum price increment
	QuantityIncrement        decimal.Decimal  `json:"quantity_increment"`         // smallest valid order quantity step
	MaximumOrderVolume       decimal.Decimal  `json:"maximum_order_volume"`       // largest quantity allowed in a single order (zero when unlimited)
	MinimumPrice             decimal.Decimal  `json:"minimum_price"`              // lowest allowed order price (zero when unlimited)
	MaximumPrice             decimal.Decimal  `json:"maximum_price"`              // highest allowed order price (zero when unlimited)
	PriceVariation           decimal.Decimal  `json:"price_variation"`            // price band half-width as an absolute price offset (zero when price banding is disabled)
	MinimumTradableShares    decimal.Decimal  `json:"minimum_tradable_shares"`    // size of one Min Tradable Contract in underlying units/shares (= MinimumTradableContracts * ContractSize; optional)
}
