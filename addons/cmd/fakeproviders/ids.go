package main

import (
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"sync/atomic"
	"time"
)

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails: crypto/rand ends the process instead
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// numbers makes ids one after another. They start at the time: after a restart from 1 the panel
// would take a new invoice for one it has.
func numbers() func() string {
	var last atomic.Int64
	last.Store(time.Now().Unix())
	return func() string { return strconv.FormatInt(last.Add(1), 10) }
}
