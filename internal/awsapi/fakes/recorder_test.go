package fakes_test

import (
	"slices"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
)

func TestRecorderRecordsMethodAndCompactTarget(t *testing.T) {
	recorder := &fakes.Recorder{}
	recorder.Record("PutBucketPolicy", "linia-tfstate-454334563305")
	recorder.Record("GetObject", "linia-tfstate-454334563305", "tfstate/state.tfstate")
	recorder.Record("ListOpenIDConnectProviders")

	want := []string{
		"PutBucketPolicy linia-tfstate-454334563305",
		"GetObject linia-tfstate-454334563305/tfstate/state.tfstate",
		"ListOpenIDConnectProviders",
	}
	if !slices.Equal(recorder.Calls, want) {
		t.Fatalf("Calls = %v, want %v", recorder.Calls, want)
	}
}

func TestRecorderSeparatesMutatingFromReadCalls(t *testing.T) {
	prefixes := []string{"Put", "Create", "Delete", "Attach", "Enable", "Update", "Tag", "Schedule"}
	recorder := &fakes.Recorder{}
	mutating := make([]string, 0, len(prefixes))
	for _, prefix := range prefixes {
		call := recorder.Record(prefix+"Thing", "target")
		mutating = append(mutating, call)
	}
	recorder.Record("GetBucketPolicy", "target")
	recorder.Record("ListObjectVersions", "target")
	recorder.Record("HeadBucket", "target")

	if got := recorder.MutatingCalls(); !slices.Equal(got, mutating) {
		t.Errorf("MutatingCalls() = %v, want %v", got, mutating)
	}
	reads := recorder.ReadCalls()
	for _, prefix := range prefixes {
		if slices.ContainsFunc(reads, func(call string) bool { return call[:len(prefix)] == prefix }) {
			t.Errorf("ReadCalls() = %v, want no %s call", reads, prefix)
		}
	}
	if len(reads) != 3 {
		t.Errorf("ReadCalls() = %v, want the three read calls", reads)
	}
	if len(recorder.Calls) != len(prefixes)+3 {
		t.Errorf("Calls = %v, want every call kept", recorder.Calls)
	}
}

func TestRecorderResetClearsCalls(t *testing.T) {
	recorder := &fakes.Recorder{}
	recorder.Record("PutBucketPolicy", "bucket")
	recorder.Reset()
	if len(recorder.Calls) != 0 {
		t.Fatalf("Calls after Reset = %v, want none", recorder.Calls)
	}
	if len(recorder.MutatingCalls()) != 0 || len(recorder.ReadCalls()) != 0 {
		t.Errorf("MutatingCalls/ReadCalls after Reset = %v/%v, want both empty", recorder.MutatingCalls(), recorder.ReadCalls())
	}
}
