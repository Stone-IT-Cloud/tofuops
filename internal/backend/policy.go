package backend

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/config"
)

// Policy document constants.
const (
	// policyVersion is the IAM policy language version every document carries.
	policyVersion = "2012-10-17"
	// managedSidPrefix marks the statements tofuops owns: a foreign statement
	// whose Sid does not start with it survives every merge untouched.
	managedSidPrefix = "Tofuops"
	// managedDenySid is the Sid of the one statement this release manages.
	managedDenySid = "TofuopsDenyInsecureTransport"
	// secureTransportCondition is the condition key S3 sets to whether the
	// request used TLS.
	secureTransportCondition = "aws:SecureTransport"
)

// policyDocument is a bucket policy whose statements stay raw JSON, so a
// foreign statement survives a merge with all of its own fields.
type policyDocument struct {
	Version   string            `json:"Version"`
	Statement []json.RawMessage `json:"Statement"`
}

// UnmarshalJSON accepts both valid shapes of Statement, a one-element array or
// a single object, keeping every statement raw so a foreign one survives a merge.
func (d *policyDocument) UnmarshalJSON(data []byte) error {
	var raw struct {
		Version   string          `json:"Version"`
		Statement json.RawMessage `json:"Statement"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	d.Version, d.Statement = raw.Version, nil
	statement := bytes.TrimSpace(raw.Statement)
	if len(statement) == 0 || string(statement) == "null" {
		return nil
	}
	if statement[0] != '[' {
		statement = append(append([]byte{'['}, statement...), ']')
	}
	return json.Unmarshal(statement, &d.Statement)
}

// insecureTransportStatement is the managed statement: it denies every S3
// request made without TLS, on the bucket and on its objects.
type insecureTransportStatement struct {
	Sid       string           `json:"Sid"`
	Effect    string           `json:"Effect"`
	Principal string           `json:"Principal"`
	Action    string           `json:"Action"`
	Resource  []string         `json:"Resource"`
	Condition policyConditions `json:"Condition"`
}

// policyConditions holds the single Bool condition of the managed statement.
type policyConditions struct {
	Bool map[string]string `json:"Bool"`
}

// BucketPolicy returns the bucket policy document tofuops manages for bucket:
// one statement, TofuopsDenyInsecureTransport, denying s3:* on the bucket and
// its objects whenever aws:SecureTransport is false.
func BucketPolicy(bucket string, _ *config.Config) string {
	statement, err := json.Marshal(insecureTransportStatement{
		Sid:       managedDenySid,
		Effect:    "Deny",
		Principal: "*",
		Action:    "s3:*",
		Resource:  []string{bucketARN(bucket), bucketARN(bucket) + "/*"},
		Condition: policyConditions{Bool: map[string]string{secureTransportCondition: "false"}},
	})
	if err != nil {
		return ""
	}
	document, err := json.Marshal(policyDocument{Version: policyVersion, Statement: []json.RawMessage{statement}})
	if err != nil {
		return ""
	}
	return string(document)
}

// MergeBucketPolicy keeps every foreign statement of existing in its original
// order, drops the existing statements whose Sid starts with Tofuops and
// appends the managed statements of desired. An empty existing policy yields
// desired; an unparsable one returns an error, because an unknown document is
// never overwritten.
func MergeBucketPolicy(existing, desired string) (string, error) {
	desiredDoc, err := parsePolicy(desired)
	if err != nil {
		return "", fmt.Errorf("the desired bucket policy is invalid: %w", err)
	}
	if strings.TrimSpace(existing) == "" {
		return desired, nil
	}
	current, err := parsePolicy(existing)
	if err != nil {
		return "", fmt.Errorf("the existing bucket policy is invalid: %w", err)
	}
	statements, err := foreignStatements(current.Statement)
	if err != nil {
		return "", err
	}
	statements = append(statements, desiredDoc.Statement...)
	merged, err := json.Marshal(policyDocument{Version: policyVersion, Statement: statements})
	if err != nil {
		return "", fmt.Errorf("encode the merged bucket policy: %w", err)
	}
	return string(merged), nil
}

// foreignStatements keeps the statements tofuops does not own, in their
// original order.
func foreignStatements(statements []json.RawMessage) ([]json.RawMessage, error) {
	kept := make([]json.RawMessage, 0, len(statements))
	for index, statement := range statements {
		sid, err := statementSid(statement)
		if err != nil {
			return nil, fmt.Errorf("statement %d of the existing bucket policy is invalid: %w", index, err)
		}
		if !strings.HasPrefix(sid, managedSidPrefix) {
			kept = append(kept, statement)
		}
	}
	return kept, nil
}

// parsePolicy decodes one policy document.
func parsePolicy(document string) (policyDocument, error) {
	var parsed policyDocument
	if err := json.Unmarshal([]byte(document), &parsed); err != nil {
		return policyDocument{}, err
	}
	return parsed, nil
}

// statementSid returns the Sid of one raw statement. A statement that is not a
// JSON object fails, because tofuops cannot tell whether it owns it.
func statementSid(statement json.RawMessage) (string, error) {
	var header struct {
		Sid string `json:"Sid"`
	}
	if err := json.Unmarshal(statement, &header); err != nil {
		return "", err
	}
	return header.Sid, nil
}

// canonicalJSON returns the canonical form of a JSON document: decoded and
// re-encoded with sorted keys, so two policies that differ only in whitespace
// or key order compare equal. A document that cannot be decoded is returned
// unchanged, which keeps the comparison textual.
func canonicalJSON(document string) string {
	var decoded any
	if err := json.Unmarshal([]byte(document), &decoded); err != nil {
		return document
	}
	encoded, err := json.Marshal(decoded)
	if err != nil {
		return document
	}
	return string(encoded)
}
