package events

import (
	"encoding/json"
	"io"
	"sync"
	"time"
)

type line struct {
	Schema string `json:"schema"`
	Event  Type   `json:"event"`
	TS     string `json:"ts"`
	Data   any    `json:"data"`
}

type NDJSON struct {
	mu sync.Mutex
	w  io.Writer
}

func NewNDJSON(w io.Writer) *NDJSON {
	return &NDJSON{w: w}
}

func (n *NDJSON) Emit(ev Event) {
	data := ev.Data
	if data == nil {
		data = struct{}{}
	}
	buf, err := json.Marshal(line{
		Schema: ev.Schema,
		Event:  ev.Type,
		TS:     ev.TS.UTC().Format(time.RFC3339),
		Data:   data,
	})
	if err != nil {
		return
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	_, _ = n.w.Write(append(buf, '\n'))
}
