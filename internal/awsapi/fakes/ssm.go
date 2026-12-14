package fakes

import (
	"context"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
)

// FakeSSM is an in-memory SSMAPI. A missing parameter answers ErrNotFound and
// a write without overwrite over an existing parameter answers
// ErrAlreadyExists.
type FakeSSM struct { //nolint:revive // the specification fixes the name FakeSSM.
	Recorder
	ErrorInjector
	parameters map[string]awsapi.Parameter
}

// SeedParameter stores a parameter without recording a call.
func (f *FakeSSM) SeedParameter(parameter awsapi.Parameter) {
	if f.parameters == nil {
		f.parameters = map[string]awsapi.Parameter{}
	}
	f.parameters[parameter.Name] = parameter
}

// GetParameter returns the parameter with its value.
func (f *FakeSSM) GetParameter(ctx context.Context, name string) (awsapi.Parameter, error) {
	f.Record("GetParameter", name)
	if err := f.injected("GetParameter"); err != nil {
		return awsapi.Parameter{}, err
	}
	parameter, ok := f.parameters[name]
	if !ok {
		return awsapi.Parameter{}, awsapi.ErrNotFound
	}
	return parameter, nil
}

// PutParameter writes a parameter, bumping its version and answering
// ErrAlreadyExists when it exists and overwrite is false.
func (f *FakeSSM) PutParameter(ctx context.Context, parameter awsapi.Parameter, overwrite bool) (awsapi.Parameter, error) {
	f.Record("PutParameter", parameter.Name)
	if err := f.injected("PutParameter"); err != nil {
		return awsapi.Parameter{}, err
	}
	if f.parameters == nil {
		f.parameters = map[string]awsapi.Parameter{}
	}
	existing, exists := f.parameters[parameter.Name]
	if exists && !overwrite {
		return awsapi.Parameter{}, awsapi.ErrAlreadyExists
	}
	written := parameter
	if written.Type == "" {
		written.Type = awsapi.ParameterTypeString
	}
	written.Version = existing.Version + 1
	f.parameters[written.Name] = written
	return written, nil
}
