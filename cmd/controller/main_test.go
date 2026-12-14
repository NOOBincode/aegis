package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenControllerJournal(t *testing.T) {
	tests := []struct {
		name         string
		enableWrites bool
		withFile     bool
		corrupt      bool
		required     bool
		wantError    bool
	}{
		{name: "writes require journal", enableWrites: true, required: true, wantError: true},
		{name: "read-only allows no journal", enableWrites: false},
		{name: "corrupt journal is rejected", enableWrites: true, withFile: true, corrupt: true, wantError: true},
		{name: "valid journal is accepted", enableWrites: true, withFile: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := ""
			if tt.withFile {
				path = filepath.Join(t.TempDir(), "journal.jsonl")
				if tt.corrupt {
					if err := os.WriteFile(path, []byte(`{"v":1`), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			journal, err := openControllerJournal(tt.enableWrites, path)
			if tt.wantError && err == nil {
				t.Fatal("expected journal setup to fail")
			}
			if !tt.wantError && err != nil {
				t.Fatalf("open journal: %v", err)
			}
			if tt.required && !errors.Is(err, errJournalRequired) {
				t.Fatalf("error=%v, want errJournalRequired", err)
			}
			if journal != nil {
				if err := journal.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
