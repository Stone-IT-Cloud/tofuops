package fakes

import (
	"context"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
)

// FakeSTS is an in-memory STSAPI.
type FakeSTS struct { //nolint:revive // the specification fixes the name FakeSTS.
	Recorder
	ErrorInjector
	// Identity is what CallerIdentity returns.
	Identity awsapi.Identity
}

// SeedIdentity sets the identity CallerIdentity returns.
func (f *FakeSTS) SeedIdentity(identity awsapi.Identity) {
	f.Identity = identity
}

// CallerIdentity records the call and returns the seeded identity.
func (f *FakeSTS) CallerIdentity(ctx context.Context) (awsapi.Identity, error) {
	f.Record("CallerIdentity")
	if err := f.injected("CallerIdentity"); err != nil {
		return awsapi.Identity{}, err
	}
	return f.Identity, nil
}
