package providertest

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
)

// The limits of the store (addon_api.yaml, the KV operations).
const (
	kvValueMax  = 64 << 10
	kvTTLMax    = 366 * 24 * 60 * 60
	kvPageMax   = 1000
	kvPageUnset = 100
	kvPageBytes = 1 << 20
	// kvRowBytes is what a key takes of the quota beside its bytes and those of its value.
	kvRowBytes = 80
)

var kvKey = regexp.MustCompile(`^[A-Za-z0-9._:/-]{1,256}$`)

// KV is the store of the installation. The tests read it and bound it; the adapter works with it by
// the API, get, put, delete and list. A payment adapter needs neither counters nor batches.
type KV struct {
	now func() time.Time

	mu     sync.Mutex
	values map[string]kvValue
	quota  int
}

type kvValue struct {
	value   []byte
	version int64
	expires time.Time // zero: it stays
}

func (v kvValue) live(now time.Time) bool {
	return v.version > 0 && (v.expires.IsZero() || v.expires.After(now))
}

// Limit is how many bytes the store takes from now on, each key with 80 of its own; 0 is no limit. A
// write past it is refused with kv_quota_exceeded.
func (kv *KV) Limit(bytes int) {
	kv.mu.Lock()
	defer kv.mu.Unlock()
	kv.quota = bytes
}

// Keys are the keys with a value that start with prefix, in order.
func (kv *KV) Keys(prefix string) []string {
	kv.mu.Lock()
	defer kv.mu.Unlock()
	return kv.keys(prefix, "")
}

// Value is what the adapter keeps under key and when it goes, the zero time for never; false without
// one.
func (kv *KV) Value(key string) (value []byte, expires time.Time, ok bool) {
	kv.mu.Lock()
	defer kv.mu.Unlock()
	v := kv.values[key]
	if !v.live(kv.now()) {
		return nil, time.Time{}, false
	}
	return slices.Clone(v.value), v.expires, true
}

func (kv *KV) keys(prefix, after string) []string {
	now := kv.now()
	var keys []string
	for _, key := range slices.Sorted(maps.Keys(kv.values)) {
		if strings.HasPrefix(key, prefix) && key > after && kv.values[key].live(now) {
			keys = append(keys, key)
		}
	}
	return keys
}

func (kv *KV) serve(r *http.Request, path string, body []byte) reply {
	kv.mu.Lock()
	defer kv.mu.Unlock()
	if path == "" && r.Method == http.MethodGet {
		return kv.list(r.URL.Query())
	}
	key, err := url.PathUnescape(path)
	if err != nil || !kvKey.MatchString(key) || key == "." || key == ".." {
		return misformed("path.key", "a key is 1 to 256 of A-Z a-z 0-9 . _ : / -").reply()
	}
	want, refused := ifMatch(r.Header)
	if refused != nil {
		return refused.reply()
	}
	switch r.Method {
	case http.MethodGet:
		return kv.get(key)
	case http.MethodPut:
		return kv.put(key, body, r.URL.Query(), want)
	case http.MethodDelete:
		return kv.delete(key, want)
	}
	return reply{status: http.StatusMethodNotAllowed}
}

// noVersion stands for no If-Match.
const noVersion = -1

// ifMatch is the version of If-Match.
func ifMatch(h http.Header) (int64, *refusal) {
	given := h.Get("If-Match")
	if given == "" {
		return noVersion, nil
	}
	version, err := strconv.ParseInt(strings.Trim(given, `"`), 10, 64)
	if err != nil {
		return 0, misformed("header.If-Match", "If-Match is a version")
	}
	return version, nil
}

func (kv *KV) get(key string) reply {
	v := kv.values[key]
	if !v.live(kv.now()) {
		return kvNotFound()
	}
	return reply{status: http.StatusOK, header: http.Header{"Content-Type": {"application/octet-stream"}, "Etag": {etag(v.version)}}, body: v.value}
}

func kvNotFound() reply {
	return (&refusal{status: http.StatusNotFound, code: "not_found"}).reply()
}

func etag(version int64) string { return `"` + strconv.FormatInt(version, 10) + `"` }

func (kv *KV) put(key string, value []byte, query url.Values, want int64) reply {
	now := kv.now()
	next := kvValue{value: value, version: kv.values[key].version + 1}
	if given := query.Get("ttl"); given != "" {
		ttl, err := strconv.ParseInt(given, 10, 64)
		if err != nil || ttl < 1 || ttl > kvTTLMax {
			return misformed("query.ttl", "range").reply()
		}
		next.expires = now.Add(time.Duration(ttl) * time.Second)
	}
	was := kv.values[key]
	absent, _ := strconv.ParseBool(query.Get("if_absent"))
	switch {
	case len(value) > kvValueMax:
		return refuse(addonauth.CodeKVValueTooLarge, "").reply()
	case absent && was.live(now), want != noVersion && (!was.live(now) || was.version != want):
		return refuse(addonauth.CodeKVVersionMismatch, "").reply()
	case kv.quota > 0 && kv.sizeWith(key, value) > kv.quota:
		return refuse(addonauth.CodeKVQuotaExceeded, "kv_mib").reply()
	}
	if kv.values == nil {
		kv.values = map[string]kvValue{}
	}
	kv.values[key] = next
	out := jsonReply(http.StatusOK, map[string]any{"version": next.version})
	out.header.Set("Etag", etag(next.version))
	return out
}

// sizeWith is what the store takes once value is under key. What has expired takes nothing: the panel
// deletes it before it refuses a write.
func (kv *KV) sizeWith(key string, value []byte) int {
	now, size := kv.now(), len(key)+len(value)+kvRowBytes
	for other, v := range kv.values {
		if other != key && v.live(now) {
			size += len(other) + len(v.value) + kvRowBytes
		}
	}
	return size
}

func (kv *KV) delete(key string, want int64) reply {
	v := kv.values[key]
	if want != noVersion && (!v.live(kv.now()) || v.version != want) {
		return refuse(addonauth.CodeKVVersionMismatch, "").reply()
	}
	delete(kv.values, key)
	return reply{status: http.StatusNoContent}
}

// list is a page of the live values in the order of their keys.
func (kv *KV) list(query url.Values) reply {
	limit := kvPageUnset
	if given := query.Get("limit"); given != "" {
		var err error
		if limit, err = strconv.Atoi(given); err != nil || limit < 1 || limit > kvPageMax {
			return misformed("query.limit", "range").reply()
		}
	}
	for _, name := range []string{"prefix", "cursor"} {
		if given := query.Get(name); given != "" && !kvKey.MatchString(given) {
			return misformed("query."+name, "a key is 1 to 256 of A-Z a-z 0-9 . _ : / -").reply()
		}
	}
	keys := kv.keys(query.Get("prefix"), query.Get("cursor"))
	items, size, next := []any{}, 0, any(nil)
	for i, key := range keys {
		v := kv.values[key]
		if size += len(v.value); i == limit || i > 0 && size > kvPageBytes {
			next = keys[i-1]
			break
		}
		items = append(items, v.listed(key))
	}
	return jsonReply(http.StatusOK, map[string]any{"items": items, "next_cursor": next})
}

func (v kvValue) listed(key string) map[string]any {
	out := map[string]any{"key": key, "version": v.version, "expires_at": nil}
	if !v.expires.IsZero() {
		out["expires_at"] = v.expires.UTC()
	}
	if utf8.Valid(v.value) && json.Valid(v.value) {
		out["value"] = json.RawMessage(v.value)
	} else {
		out["value_base64"] = v.value
	}
	return out
}
