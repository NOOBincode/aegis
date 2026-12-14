package v1alpha1

import "testing"

func TestResourceSnapshotMatches(t *testing.T) {
	base := &ResourceSnapshot{
		UID: "uid-1", ResourceVersion: "10", ObjectHash: "sha256:abc",
		Payload: map[string]any{"spec": map[string]any{"replicas": int32(2)}},
	}
	tests := []struct {
		name  string
		other *ResourceSnapshot
		want  bool
	}{
		{name: "same identity and numeric value", other: &ResourceSnapshot{
			UID: "uid-1", ResourceVersion: "10", ObjectHash: "sha256:abc",
			Payload: map[string]any{"spec": map[string]any{"replicas": int64(2)}},
		}, want: true},
		{name: "different resource version", other: &ResourceSnapshot{
			UID: "uid-1", ResourceVersion: "11", ObjectHash: "sha256:abc", Payload: base.Payload,
		}},
		{name: "different object hash", other: &ResourceSnapshot{
			UID: "uid-1", ResourceVersion: "10", ObjectHash: "sha256:def", Payload: base.Payload,
		}},
		{name: "missing identity", other: &ResourceSnapshot{
			ResourceVersion: "10", ObjectHash: "sha256:abc", Payload: base.Payload,
		}},
		{name: "nil snapshot", other: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := base.Matches(tt.other); got != tt.want {
				t.Fatalf("Matches()=%v, want %v", got, tt.want)
			}
		})
	}
	var nilSnapshot *ResourceSnapshot
	if nilSnapshot.Matches(base) {
		t.Fatal("nil snapshot must not match")
	}
}
