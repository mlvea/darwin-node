package hwgate

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestAppendRecordWritesJSONL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "trace.jsonl")
	if err := AppendRecord(path, TraceRecord{Stage: "0", Check: "nofile", OK: true, Detail: "65536"}); err != nil {
		t.Fatal(err)
	}
	if err := AppendRecord(path, TraceRecord{Stage: "0", Check: "slots", OK: false, Detail: "1/2"}); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	var got []TraceRecord
	for sc.Scan() {
		var rec TraceRecord
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			t.Fatal(err)
		}
		got = append(got, rec)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got[0].OK || got[1].OK || got[1].Check != "slots" {
		t.Fatalf("%+v", got)
	}
}
