package hclrepo_test

import (
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/hclrepo"
)

func TestOpenTofuSatisfiable(t *testing.T) {
	cases := []struct {
		constraint string
		version    string
		want       bool
	}{
		{">= 1.15.8", "1.13.11", false},
		{"~> 1.13", "1.13.11", true},
		{">= 1.1, < 2.0", "1.13.11", true},
		{">= 1.1, < 2.0", "2.0.0", false},
		{"= 1.13.11", "1.13.11", true},
		{"", "1.13.11", true},
		{"> 1.13.11", "1.13.11", false},
		{"<= 1.13.11", "1.13.11", true},
		{"< 1.13", "1.13.0", false},
		{"~> 1.13.2", "1.13.11", true},
		{"~> 1.13.2", "1.14.0", false},
	}
	for _, tc := range cases {
		got, err := hclrepo.OpenTofuSatisfiable(tc.constraint, tc.version)
		if err != nil {
			t.Errorf("%q vs %q: unexpected error %v", tc.constraint, tc.version, err)
		}
		if got != tc.want {
			t.Errorf("%q vs %q = %v, want %v", tc.constraint, tc.version, got, tc.want)
		}
	}
}

func TestOpenTofuSatisfiableAcceptsUnknownSyntax(t *testing.T) {
	got, err := hclrepo.OpenTofuSatisfiable("not a constraint", "1.13.11")

	if !got {
		t.Errorf("unknown syntax = false, want true so an unparsed constraint never fails a check")
	}
	if err == nil {
		t.Error("unknown syntax returned no error, want an explanation")
	}
}
