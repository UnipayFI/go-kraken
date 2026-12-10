package kraken

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/UnipayFI/go-kraken/client"
	"github.com/UnipayFI/go-kraken/common"
	"github.com/UnipayFI/go-kraken/request"
	"github.com/go-resty/resty/v2"
)

// TestWithHTTPClient checks that responses fetched through a caller-supplied
// resty client are decoded with the SDK's JSON codec (format-tagged times),
// and that the caller's client keeps its own JSON settings.
func TestWithHTTPClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"error":[],"result":{"unixtime":1790567886,"rfc1123":"Mon, 28 Sep 26 03:58:06 +0000"}}`)
	}))
	defer srv.Close()

	rc := resty.New()
	unmarshaler := reflect.ValueOf(rc.JSONUnmarshal).Pointer()
	c := NewClient(client.WithHTTPClient(rc), client.WithBaseURL(srv.URL))
	if c.GetHttpClient() != rc {
		t.Fatal("WithHTTPClient: the supplied resty client is not used")
	}
	resp, err := c.NewGetServerTimeService().Do(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.UnixTime.Unix(); got != 1790567886 {
		t.Errorf("UnixTime = %d, want 1790567886", got)
	}
	if reflect.ValueOf(rc.JSONUnmarshal).Pointer() != unmarshaler {
		t.Error("WithHTTPClient: the caller's JSON unmarshaler was replaced")
	}
}

// TestLedgersJSONRequest verifies signed JSON POST encoding, HMAC signing over
// the raw JSON body, and decoding of quoted_amount/quoted_fee on Ledgers.
func TestLedgersJSONRequest(t *testing.T) {
	secret := base64.StdEncoding.EncodeToString([]byte("test-secret-bytes"))
	const fixedNonce int64 = 1700000000123

	var gotContentType, gotKey, gotSign string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotContentType = r.Header.Get("Content-Type")
		gotKey = r.Header.Get("API-Key")
		gotSign = r.Header.Get("API-Sign")
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"error":[],"result":{"ledger":{"L1":{"refid":"TQE4MS-W66A2-HNRLCE","time":1700000000.5,"type":"trade","subtype":"","aclass":"currency","asset":"XXBT","amount":"0.01","fee":"0.0001","balance":"1.00","quoted_amount":"350.25","quoted_fee":"3.50"}},"count":null,"cursor":{"next":""}}}`)
	}))
	defer srv.Close()

	c := NewClient(
		client.WithAuth("k-test", secret),
		client.WithBaseURL(srv.URL),
		client.WithNonce(func() int64 { return fixedNonce }),
	)

	resp, err := c.NewGetLedgersService().
		SetWithCursor(true).
		SetStart("1700000000").
		SetEnd("L4UESK-AAQIN-673222").
		SetRefIDs(LedgerRefID{Type: LedgerRefTypeTrade, ID: "TQE4MS-W66A2-HNRLCE"}).
		SetQuote(LedgerQuote{Asset: "USD"}).
		Do(context.Background())
	if err != nil {
		t.Fatalf("Ledgers JSON request failed: %v", err)
	}

	if gotContentType != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", gotContentType)
	}
	if gotKey != "k-test" {
		t.Errorf("API-Key = %q, want k-test", gotKey)
	}
	wantSign, err := request.HMACSign(secret, "/0/private/Ledgers", "1700000000123", string(gotBody))
	if err != nil {
		t.Fatal(err)
	}
	if gotSign != wantSign {
		t.Errorf("API-Sign = %q, want %q (body=%s)", gotSign, wantSign, gotBody)
	}

	var sent map[string]any
	if err := common.JSONUnmarshal(gotBody, &sent); err != nil {
		t.Fatalf("unmarshal sent body %s: %v", gotBody, err)
	}
	if sent["nonce"] != float64(fixedNonce) {
		t.Errorf("nonce = %#v, want %d", sent["nonce"], fixedNonce)
	}
	if sent["with_cursor"] != true {
		t.Errorf("with_cursor = %#v, want true", sent["with_cursor"])
	}
	if sent["start"] != float64(1700000000) {
		t.Errorf("start = %#v, want 1700000000", sent["start"])
	}
	if sent["end"] != "L4UESK-AAQIN-673222" {
		t.Errorf("end = %#v, want L4UESK-AAQIN-673222", sent["end"])
	}
	quote, _ := sent["quote"].(map[string]any)
	if quote["asset"] != "USD" || quote["aclass"] != "currency" {
		t.Errorf("quote = %#v, want {asset:USD, aclass:currency}", sent["quote"])
	}
	refids, _ := sent["refids"].([]any)
	if len(refids) != 1 {
		t.Fatalf("refids = %#v, want 1 element", sent["refids"])
	}
	ref0, _ := refids[0].(map[string]any)
	if ref0["type"] != "trade" || ref0["id"] != "TQE4MS-W66A2-HNRLCE" {
		t.Errorf("refids[0] = %#v, want {type:trade, id:TQE4MS-W66A2-HNRLCE}", ref0)
	}

	entry, ok := resp.Ledger["L1"]
	if !ok {
		t.Fatalf("missing ledger L1 in response: %+v", resp.Ledger)
	}
	if entry.QuotedAmount.String() != "350.25" || entry.QuotedFee.String() != "3.5" {
		t.Errorf("quoted = (%s, %s), want (350.25, 3.5)", entry.QuotedAmount, entry.QuotedFee)
	}

	// Without refids or quote, Ledgers still uses form-urlencoded POST.
	if _, err := c.NewGetLedgersService().SetWithCursor(true).Do(context.Background()); err != nil {
		t.Fatalf("Ledgers form request failed: %v", err)
	}
	if gotContentType != "application/x-www-form-urlencoded" {
		t.Errorf("default Ledgers Content-Type = %q, want application/x-www-form-urlencoded", gotContentType)
	}
}
