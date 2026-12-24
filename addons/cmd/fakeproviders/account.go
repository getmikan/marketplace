package main

import (
	"maps"
	"net/http"
	"net/url"
)

// account is a shop at a provider: its keys, and the address for notifications as it is entered in
// the dashboard.
type account struct {
	Credentials map[string]string `json:"credentials"`
	NotifyURL   string            `json:"notify_url"`
}

func (a account) check(needs []string) error {
	for _, name := range needs {
		if a.Credentials[name] == "" {
			return refuse(http.StatusBadRequest, "credentials lack "+name)
		}
	}
	if a.NotifyURL == "" {
		return nil
	}
	if u, err := url.Parse(a.NotifyURL); err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
		return refuse(http.StatusBadRequest, "notify_url is no http or https address")
	}
	return nil
}

// forged is the shop as somebody without its key has it.
func (a account) forged(signer string) account {
	a.Credentials = maps.Clone(a.Credentials)
	a.Credentials[signer] = "not-" + a.Credentials[signer]
	return a
}
