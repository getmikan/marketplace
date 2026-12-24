package main

import "net/http"

const (
	outageOff    = "off"
	outageAnswer = "answer"
	outageSilent = "silent"
)

// outage is a provider that does not work: it answers every request alike, or none.
type outage struct {
	Mode   string `json:"mode"`
	Status int    `json:"status"`
	Body   string `json:"body"`
}

func (o outage) check() error {
	switch {
	case o.Mode == outageAnswer && o.Status >= http.StatusOK && o.Status <= 599:
		return nil
	case o.Mode == outageAnswer:
		return refuse(http.StatusBadRequest, "status is from 200 to 599")
	case (o.Mode == outageOff || o.Mode == outageSilent) && o.Status == 0 && o.Body == "":
		return nil
	}
	return refuse(http.StatusBadRequest, "mode is answer with a status, silent or off")
}
