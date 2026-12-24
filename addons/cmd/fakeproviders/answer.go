package main

import (
	"encoding/json"
	"net/http"
)

// The bodies the providers take.
const (
	typeForm = "application/x-www-form-urlencoded"
	typeJSON = "application/json"
)

// answer is what a provider answers. No body is an empty one, and raw goes out as it is.
type answer struct {
	status int
	body   any
}

// raw is a body that is not made here.
type raw string

// object is a JSON object of an answer.
type object map[string]any

func (a answer) write(w http.ResponseWriter) {
	var body []byte
	switch b := a.body.(type) {
	case nil:
	case raw:
		body = []byte(b)
	default:
		var err error
		if body, err = json.Marshal(b); err != nil {
			http.Error(w, "the answer cannot be written as JSON", http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", typeJSON)
	w.WriteHeader(a.status)
	// The other side is gone when this fails: nobody is left to tell.
	_, _ = w.Write(body)
}

func ok(body any) answer { return answer{status: http.StatusOK, body: body} }
