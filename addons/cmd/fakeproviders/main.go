// Command fakeproviders stands in for the payment providers of the official adapters on a stand:
// one process answers at every api_hosts of their manifests, by SNI, and a control port plays the
// buyer and the provider's dashboard. No money and no provider is behind it. It is a tool of the
// stands, not an addon: it has no manifest, and no catalog lists its image.
//
//	fakeproviders -hosts
//	fakeproviders -cert providers.pem -key providers.key -control :8081
//
// The certificate is the stand's own, for all the names -hosts prints; the stand points the names
// at this process and whoever calls the providers trusts its CA. Notifications go out by the
// system's roots, so SSL_CERT_FILE names the CA when the panel's certificate is of the stand too.
//
// The control port speaks JSON and asks for no key: keep it inside the stand. PROVIDER is cardlink,
// cryptobot, cryptobot-testnet, platega, rollypay, tribute or yookassa.
//
//	PUT  /PROVIDER/account             {"credentials": {"shop_id": "…", "secret_key": "…"}, "notify_url": "https://…"}
//	                                   the shop, by the names of the adapter's form; without it every key is refused
//	PUT  /PROVIDER/outage              {"mode": "answer", "status": 500, "body": "…"}, {"mode": "silent"} or {"mode": "off"}
//	GET  /PROVIDER/bills               what was created, and GET /PROVIDER/bills/ID for one
//	POST /PROVIDER/bills/ID/pay        {} or another sum: {"amount": "1.00", "currency": "USD"}; "status" is a
//	                                   word of the provider other than the one of a paid bill: "UNDERPAID".
//	                                   "FAIL" of Cardlink is a refused card, and the bill takes another
//	POST /PROVIDER/bills/ID/cancel
//	POST /PROVIDER/bills/ID/refund
//	POST /PROVIDER/bills/ID/notify     {} or {"forged": true}; answers with the HTTP status of the panel
//	PUT  /tribute/products             [{"id": 11, "type": "digital", "amount": 19900, "currency": "RUB", "status": "approved", "link": "https://…"}]
//	POST /tribute/purchases            {"product_id": 11, "telegram_user_id": 7012345678}, which is a bill from then on
//
// A change of a bill sends nothing by itself, so a stand can lose a notification; the same one
// goes out as often as notify is called. A forged one is signed with another key. YooKassa signs
// nothing, the panel goes by the address: -yookassa-from is the local address the true ones leave
// from, one of YooKassa's own, and the forged ones leave from any other.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

const (
	headerTimeout = 10 * time.Second
	// requestTimeout is longer than any adapter waits: a silent provider must not hang up first.
	requestTimeout = 2 * time.Minute
	headerMax      = 32 << 10
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, slog.New(slog.NewTextHandler(os.Stderr, nil))); err != nil {
		fmt.Fprintln(os.Stderr, "fakeproviders:", err)
		os.Exit(1)
	}
}

// options are the flags of a run.
type options struct {
	listen, control, cert, key string
	yooKassaFrom               netip.Addr
	hosts                      bool
}

func parseOptions(args []string) (options, error) {
	var o options
	fs := flag.NewFlagSet("fakeproviders", flag.ContinueOnError)
	fs.StringVar(&o.listen, "listen", ":443", "the address of the providers' APIs, HTTPS")
	fs.StringVar(&o.control, "control", "127.0.0.1:8081", "the address of the control port, HTTP")
	fs.StringVar(&o.cert, "cert", "", "the certificate for the names of the providers, PEM")
	fs.StringVar(&o.key, "key", "", "its key, PEM")
	fs.TextVar(&o.yooKassaFrom, "yookassa-from", netip.Addr{}, "the local address the notifications of YooKassa leave from")
	fs.BoolVar(&o.hosts, "hosts", false, "print the names of the providers and exit")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() != 0 || !o.hosts && (o.cert == "" || o.key == "") {
		return o, errors.New("want -hosts, or -cert FILE -key FILE")
	}
	return o, nil
}

func run(ctx context.Context, args []string, out io.Writer, log *slog.Logger) error {
	o, err := parseOptions(args)
	if err != nil {
		return err
	}
	f := newFleet(log, o.yooKassaFrom)
	if o.hosts {
		_, err := fmt.Fprintln(out, strings.Join(f.hosts(), "\n"))
		return err
	}
	cert, err := tls.LoadX509KeyPair(o.cert, o.key)
	if err != nil {
		return err
	}
	config, err := f.tlsConfig(cert)
	if err != nil {
		return err
	}
	apis, control := newServer(o.listen, f, log), newServer(o.control, f.control(), log)
	apis.TLSConfig = config
	failed := make(chan error, 2)
	go func() { failed <- apis.ListenAndServeTLS("", "") }()
	go func() { failed <- control.ListenAndServe() }()
	select {
	case <-ctx.Done():
	case err = <-failed:
	}
	// Not Shutdown: it would wait for the requests a silent provider holds.
	return errors.Join(err, apis.Close(), control.Close())
}

func newServer(addr string, h http.Handler, log *slog.Logger) *http.Server {
	return &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: headerTimeout, ReadTimeout: requestTimeout, IdleTimeout: requestTimeout,
		MaxHeaderBytes: headerMax, ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn)}
}
