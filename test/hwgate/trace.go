package hwgate

import (
	"encoding/json"
	"os"
	"time"
)

// TraceRecord is one JSONL line the gate appends for recalibration.
// Stage 0 writes a line per check. A hardware run of a later stage
// appends the same envelope with that stage's name.
type TraceRecord struct {
	Time   time.Time `json:"time"`
	Stage  string    `json:"stage"`
	Check  string    `json:"check,omitempty"`
	OK     bool      `json:"ok"`
	Detail string    `json:"detail,omitempty"`
}

// AppendRecord adds one JSON object as a line. The directory must exist.
func AppendRecord(path string, rec TraceRecord) error {
	if rec.Time.IsZero() {
		rec.Time = time.Now().UTC()
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}
