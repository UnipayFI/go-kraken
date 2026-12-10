package request

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/UnipayFI/go-kraken/client"
	"github.com/UnipayFI/go-kraken/common"
)

// apiResponse is Kraken's uniform REST envelope. "error" is empty on success
// and otherwise holds "ECategory:Detail" strings; "result" carries the
// endpoint-specific payload.
type apiResponse[T any] struct {
	Error  []string `json:"error"`
	Result T        `json:"result"`
}

// Do executes the request and decodes the envelope's result field into *T. A
// non-empty error array is returned as a *client.APIError.
func Do[T any](r *Request) (resp *T, err error) {
	if r.err != nil {
		return nil, r.err
	}
	if err = r.prepare(); err != nil {
		return nil, err
	}

	r.client.GetLogger().Debugf("request: %s %s", r.method, r.r.URL)
	defer func() {
		if err != nil {
			r.client.GetLogger().Errorf("request %s %s failed: %s", r.method, r.r.URL, err)
		}
	}()

	response, err := r.r.Send()
	if err != nil {
		return nil, err
	}
	body := response.Body()
	r.client.GetLogger().Debugf("response: %s", common.BytesToString(body))

	var out apiResponse[T]
	if uerr := common.JSONUnmarshal(body, &out); uerr != nil {
		// The body was not a well-formed envelope (gateway error, HTML, ...)
		// or its result did not decode into T.
		return nil, fmt.Errorf("request failed (status %d): %s: %w", response.StatusCode(), common.BytesToString(body), uerr)
	}
	if len(out.Error) > 0 {
		return nil, &client.APIError{Errors: out.Error}
	}
	return &out.Result, nil
}

// DoRawResult executes the request and returns the raw JSON bytes of the
// envelope's "result" field (after verifying the error array is empty). Tests
// use it to diff the real response shape against the typed structs.
func DoRawResult(r *Request) ([]byte, error) {
	if r.err != nil {
		return nil, r.err
	}
	if err := r.prepare(); err != nil {
		return nil, err
	}
	response, err := r.r.Send()
	if err != nil {
		return nil, err
	}
	body := response.Body()
	var env struct {
		Error  []string       `json:"error"`
		Result jsontext.Value `json:"result"`
	}
	if uerr := common.JSONUnmarshal(body, &env); uerr != nil {
		return nil, fmt.Errorf("request failed (status %d): %s: %w", response.StatusCode(), common.BytesToString(body), uerr)
	}
	if len(env.Error) > 0 {
		return nil, &client.APIError{Errors: env.Error}
	}
	return env.Result, nil
}

// DoBare executes the request and decodes the whole response body into *T, for
// endpoints that return the object itself instead of the {error, result}
// envelope (e.g. /affiliate/v1/*). A non-2xx status is returned as a
// *client.ProblemError when the body is problem+json.
func DoBare[T any](r *Request) (resp *T, err error) {
	if r.err != nil {
		return nil, r.err
	}
	if err = r.prepare(); err != nil {
		return nil, err
	}

	r.client.GetLogger().Debugf("request: %s %s", r.method, r.r.URL)
	defer func() {
		if err != nil {
			r.client.GetLogger().Errorf("request %s %s failed: %s", r.method, r.r.URL, err)
		}
	}()

	response, err := r.r.Send()
	if err != nil {
		return nil, err
	}
	body := response.Body()
	r.client.GetLogger().Debugf("response: %s", common.BytesToString(body))

	if response.IsError() {
		var problem client.ProblemError
		if uerr := common.JSONUnmarshal(body, &problem); uerr == nil && problem.Status != 0 {
			return nil, &problem
		}
		return nil, fmt.Errorf("request failed (status %d): %s", response.StatusCode(), common.BytesToString(body))
	}
	var out T
	if uerr := common.JSONUnmarshal(body, &out); uerr != nil {
		return nil, fmt.Errorf("request failed (status %d): %s: %w", response.StatusCode(), common.BytesToString(body), uerr)
	}
	return &out, nil
}

// DoRaw executes the request and returns the raw, undecoded response body.
func DoRaw(r *Request) ([]byte, error) {
	if r.err != nil {
		return nil, r.err
	}
	if err := r.prepare(); err != nil {
		return nil, err
	}
	response, err := r.r.Send()
	if err != nil {
		return nil, err
	}
	return response.Body(), nil
}

// prepare finalizes the URL, body and (when private) the API-Key / API-Sign
// signing headers. For a signed POST the nonce is injected into the body and
// the signature is computed over uriPath + SHA256(nonce + postData), using the
// exact bytes that go on the wire. A signed GET has no body: the nonce travels
// in the API-Nonce header and the signed uriPath includes the query string.
func (r *Request) prepare() error {
	r.r.URL = r.fullURL()
	r.r.Method = r.method

	if !r.needSign {
		if r.hasJSON {
			var raw []byte
			if r.jsonBody == nil {
				raw = []byte("{}")
			} else {
				var err error
				raw, err = common.JSONMarshal(r.jsonBody)
				if err != nil {
					return err
				}
			}
			r.r.SetHeader("Content-Type", "application/json")
			r.r.SetBody(raw)
			return nil
		}
		// Public POST endpoints still carry their params as a form body.
		if r.method == http.MethodPost && len(r.params) > 0 {
			r.r.SetHeader("Content-Type", "application/x-www-form-urlencoded")
			r.r.SetBody(r.params.Encode())
		}
		return nil
	}
	apiKey := r.client.GetAPIKey()
	secret := r.client.GetAPISecret()
	if apiKey == "" || secret == "" {
		return errors.New("missing credentials: configure client.WithAuth(apiKey, apiSecret)")
	}

	nonceVal := r.client.Nonce()
	nonce := strconv.FormatInt(nonceVal, 10)
	uriPath, postData := r.path, ""
	if r.hasJSON {
		payload := map[string]any{}
		switch b := r.jsonBody.(type) {
		case nil:
		case map[string]any:
			for k, v := range b {
				payload[k] = v
			}
		default:
			return errors.New("signed JSON request body must be a map[string]any")
		}
		payload["nonce"] = nonceVal
		raw, err := common.JSONMarshal(payload)
		if err != nil {
			return err
		}
		postData = string(raw)
	} else if r.method == http.MethodGet {
		if len(r.params) > 0 {
			uriPath += "?" + r.params.Encode()
		}
	} else {
		r.params.Set("nonce", nonce)
		postData = r.params.Encode()
	}

	var (
		sign string
		err  error
	)
	if fn := r.client.GetSignFn(); fn != nil {
		sign, err = fn(secret, uriPath, nonce, postData)
	} else {
		sign, err = HMACSign(secret, uriPath, nonce, postData)
	}
	if err != nil {
		return err
	}

	r.r.SetHeader("API-Key", apiKey)
	r.r.SetHeader("API-Sign", sign)
	if r.method == http.MethodGet {
		r.r.SetHeader("API-Nonce", nonce)
		return nil
	}
	if r.hasJSON {
		r.r.SetHeader("Content-Type", "application/json")
		r.r.SetBody(postData)
		return nil
	}
	r.r.SetHeader("Content-Type", "application/x-www-form-urlencoded")
	r.r.SetBody(postData)
	return nil
}
