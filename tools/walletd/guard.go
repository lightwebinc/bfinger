package main

import (
	"mime"
	"net"
	"net/http"
	"strings"
)

// local refuses a request a web page could have made, and passes the rest
// to next. The wallet's HTTP faces carry no authentication and walletd has
// no permission layer: the originator a caller names is a label, not a
// grant. What keeps a page in a browser out:
//
//   - Host must be the loopback address the server listens on (127.0.0.1,
//     [::1] or localhost, with its port): a rebound DNS name is refused, so
//     a page cannot read an answer.
//   - Sec-Fetch-Site, which every current browser sends, must be none or
//     same-origin: a cross-site request is refused before it runs.
//   - Content-Type must be contentType (application/json, or the wire's
//     application/octet-stream). A page can send only text/plain and the
//     form types without a CORS preflight, and the preflight (OPTIONS) is
//     refused, so a cross-origin call never reaches the wallet.
//
// An Origin header is not refused on its own: the Go clients send one
// (jsonwallet sends http://<originator>, the SDK's wire client the bare
// originator) and an application's wallet must keep working.
func local(port, contentType string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if !loopbackHost(r.Host, port) {
			refuse(rw, r, http.StatusMisdirectedRequest, "host %q", r.Host)
			return
		}
		if s := r.Header.Get("Sec-Fetch-Site"); s != "" && s != "none" && s != "same-origin" {
			refuse(rw, r, http.StatusForbidden, "Sec-Fetch-Site %q", s)
			return
		}
		if r.Method == http.MethodPost {
			if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != contentType {
				refuse(rw, r, http.StatusUnsupportedMediaType, "Content-Type %q", r.Header.Get("Content-Type"))
				return
			}
		}
		next.ServeHTTP(rw, r)
	})
}

func loopbackHost(host, port string) bool {
	h, p, err := net.SplitHostPort(host)
	if err != nil || p != port {
		return false
	}
	return h == "127.0.0.1" || h == "::1" || strings.EqualFold(h, "localhost")
}

func refuse(rw http.ResponseWriter, r *http.Request, status int, format string, v ...any) {
	logf("refused %s %s: "+format, append([]any{r.Method, r.URL.Path}, v...)...)
	http.Error(rw, "walletd: request refused", status)
}

func portOf(addr string) string {
	_, p, _ := net.SplitHostPort(addr)
	return p
}
