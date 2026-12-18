package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/bsv-blockchain/go-sdk/wallet"
)

// maxJSONCall bounds one call's body: createAction with its input BEEF, as
// an array of byte values, is the largest a caller sends.
const maxJSONCall = 32 << 20

// The BRC-100 HTTP JSON interface, as a desktop wallet application serves it
// on loopback (port 3321): each call POSTs its arguments as JSON to
// base/<name> and gets its result as JSON. bcommon's jsonwallet (the SDK's
// HTTPWalletJSON) is the client; the borg CLI and every b-app that takes a
// json+http wallet URL reach walletd through it.
type jsonCall func(ctx context.Context, w wallet.Interface, body []byte, originator string) (any, error)

// arg decodes the call's arguments into A and calls f with them.
func arg[A, R any](f func(wallet.Interface, context.Context, A, string) (R, error)) jsonCall {
	return func(ctx context.Context, w wallet.Interface, body []byte, originator string) (any, error) {
		var a A
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := json.Unmarshal(body, &a); err != nil {
				return nil, badArgs{err}
			}
		}
		return f(w, ctx, a, originator)
	}
}

type badArgs struct{ error }

var jsonCalls = map[string]jsonCall{
	"createAction":                 arg(wallet.Interface.CreateAction),
	"signAction":                   arg(wallet.Interface.SignAction),
	"abortAction":                  arg(wallet.Interface.AbortAction),
	"listActions":                  arg(wallet.Interface.ListActions),
	"internalizeAction":            arg(wallet.Interface.InternalizeAction),
	"listOutputs":                  arg(wallet.Interface.ListOutputs),
	"relinquishOutput":             arg(wallet.Interface.RelinquishOutput),
	"getPublicKey":                 arg(wallet.Interface.GetPublicKey),
	"revealCounterpartyKeyLinkage": arg(wallet.Interface.RevealCounterpartyKeyLinkage),
	"revealSpecificKeyLinkage":     arg(wallet.Interface.RevealSpecificKeyLinkage),
	"encrypt":                      arg(wallet.Interface.Encrypt),
	"decrypt":                      arg(wallet.Interface.Decrypt),
	"createHmac":                   arg(wallet.Interface.CreateHMAC),
	"verifyHmac":                   arg(wallet.Interface.VerifyHMAC),
	"createSignature":              arg(wallet.Interface.CreateSignature),
	"verifySignature":              arg(wallet.Interface.VerifySignature),
	"acquireCertificate":           arg(wallet.Interface.AcquireCertificate),
	"listCertificates":             arg(wallet.Interface.ListCertificates),
	"proveCertificate":             arg(wallet.Interface.ProveCertificate),
	"relinquishCertificate":        arg(wallet.Interface.RelinquishCertificate),
	"discoverByIdentityKey":        arg(wallet.Interface.DiscoverByIdentityKey),
	"discoverByAttributes":         arg(wallet.Interface.DiscoverByAttributes),
	"isAuthenticated":              arg(wallet.Interface.IsAuthenticated),
	"waitForAuthentication":        arg(wallet.Interface.WaitForAuthentication),
	"getHeight":                    arg(wallet.Interface.GetHeight),
	"getHeaderForHeight":           arg(wallet.Interface.GetHeaderForHeight),
	"getNetwork":                   arg(wallet.Interface.GetNetwork),
	"getVersion":                   arg(wallet.Interface.GetVersion),
}

// serveJSON serves w over the JSON interface. Like the wire, it carries no
// authentication: it is bound to loopback, and the wallet keys what it
// permits by the originator a caller names.
func serveJSON(w wallet.Interface) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if r.Method != http.MethodPost {
			jsonError(rw, http.StatusMethodNotAllowed, "POST a call")
			return
		}
		call, ok := jsonCalls[name]
		if !ok {
			jsonError(rw, http.StatusNotFound, "unknown call")
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxJSONCall+1))
		if err != nil || len(body) > maxJSONCall {
			jsonError(rw, http.StatusRequestEntityTooLarge, "call too large")
			return
		}
		origin := originator(r)
		res, err := call(r.Context(), w, body, origin)
		if err != nil {
			// The SDK's client reports the status and the body; the log
			// keeps the reason where an operator reads it too.
			log.Printf("json %s from %q: %v", name, origin, err)
			jsonError(rw, http.StatusBadRequest, err.Error())
			return
		}
		out, err := json.Marshal(res)
		if err != nil {
			jsonError(rw, http.StatusInternalServerError, err.Error())
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write(out)
	})
}

// originator is the caller's name: the Originator header the Go and
// TypeScript clients send, or else the host of Origin.
func originator(r *http.Request) string {
	if o := r.Header.Get("Originator"); o != "" {
		return o
	}
	if o := r.Header.Get("Origin"); o != "" {
		if u, err := url.Parse(o); err == nil && u.Host != "" {
			return u.Host
		}
		return o
	}
	return ""
}

func jsonError(rw http.ResponseWriter, status int, msg string) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	_ = json.NewEncoder(rw).Encode(struct {
		IsError bool   `json:"isError"`
		Message string `json:"message"`
	}{true, msg})
}

var errNotLoopback = errors.New("must be a loopback address: the wallet's HTTP interfaces carry no authentication")
