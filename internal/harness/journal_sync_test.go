package harness

import (
	"errors"
	"testing"
)

type syncFailureFile struct {
	err error
}

func (f *syncFailureFile) Write(p []byte) (int, error) { return len(p), nil }
func (f *syncFailureFile) Sync() error                 { return f.err }
func (f *syncFailureFile) Close() error                { return nil }

func TestJournalFsyncFailureDoesNotAdvance(t *testing.T) {
	injected := errors.New("injected fsync failure")
	journal := &Journal{f: &syncFailureFile{err: injected}}
	if err := journal.Append(Event{Type: EventIntent}); !errors.Is(err, injected) {
		t.Fatalf("error=%v, want injected fsync failure", err)
	}
	if journal.seq != 0 || journal.last != "" {
		t.Fatalf("failed sync advanced journal state: seq=%d last=%q", journal.seq, journal.last)
	}
	journal.f = &syncFailureFile{}
	if err := journal.Append(Event{Type: EventIntent}); err != nil {
		t.Fatal(err)
	}
	if journal.seq != 1 {
		t.Fatalf("retry seq=%d, want 1", journal.seq)
	}
}
