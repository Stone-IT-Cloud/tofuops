package fakes_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
)

const testBucket = "linia-tfstate-454334563305"

func newBucket() *fakes.FakeBucket {
	fake := &fakes.FakeBucket{}
	fake.SeedBucket(testBucket, "us-east-1")
	return fake
}

func newVersionedBucket(t *testing.T) *fakes.FakeBucket {
	t.Helper()
	fake := newBucket()
	if err := fake.PutVersioning(context.Background(), testBucket, awsapi.VersioningEnabled); err != nil {
		t.Fatalf("PutVersioning: %v", err)
	}
	return fake
}

func TestFakeBucketInjectedErrorIsAccessDenied(t *testing.T) {
	fake := newBucket()
	fake.SetError("PutBucketPolicy", awsapi.ErrAccessDenied)

	err := fake.PutBucketPolicy(context.Background(), testBucket, `{"Version":"2012-10-17"}`)
	if !errors.Is(err, awsapi.ErrAccessDenied) {
		t.Fatalf("PutBucketPolicy error = %v, want ErrAccessDenied", err)
	}
	if len(fake.Calls) != 1 || fake.Calls[0] != "PutBucketPolicy "+testBucket {
		t.Errorf("Calls = %v, want one recorded PutBucketPolicy call", fake.Calls)
	}
}

func TestFakeBucketUnsetPolicyIsNotFoundWithOneCall(t *testing.T) {
	fake := newBucket()

	_, err := fake.GetBucketPolicy(context.Background(), testBucket)
	if !errors.Is(err, awsapi.ErrNotFound) {
		t.Fatalf("GetBucketPolicy error = %v, want ErrNotFound", err)
	}
	if len(fake.Calls) != 1 || fake.Calls[0] != "GetBucketPolicy "+testBucket {
		t.Errorf("Calls = %v, want exactly one recorded GetBucketPolicy call", fake.Calls)
	}
}

func TestFakeBucketPutPolicyIsMutatingAndNotRead(t *testing.T) {
	fake := newBucket()
	policy := `{"Version":"2012-10-17","Statement":[]}`

	if err := fake.PutBucketPolicy(context.Background(), testBucket, policy); err != nil {
		t.Fatalf("PutBucketPolicy: %v", err)
	}
	want := "PutBucketPolicy " + testBucket
	if mutating := fake.MutatingCalls(); !slices.Contains(mutating, want) {
		t.Errorf("MutatingCalls() = %v, want it to contain %q", mutating, want)
	}
	if reads := fake.ReadCalls(); slices.Contains(reads, want) {
		t.Errorf("ReadCalls() = %v, want it to exclude %q", reads, want)
	}

	got, err := fake.GetBucketPolicy(context.Background(), testBucket)
	if err != nil || got != policy {
		t.Fatalf("GetBucketPolicy = %q, %v; want %q", got, err, policy)
	}
	if !slices.Contains(fake.ReadCalls(), "GetBucketPolicy "+testBucket) {
		t.Errorf("ReadCalls() = %v, want the GetBucketPolicy call", fake.ReadCalls())
	}
}

// TestFakeBucketUnsetSettingsAreNotFound covers the settings S3 answers with a
// "not configured" error rather than an empty value.
func TestFakeBucketUnsetSettingsAreNotFound(t *testing.T) {
	fake := newBucket()
	ctx := context.Background()
	reads := []struct {
		method string
		run    func() error
	}{
		{"GetEncryption", func() error { _, err := fake.GetEncryption(ctx, testBucket); return err }},
		{"GetPublicAccessBlock", func() error { _, err := fake.GetPublicAccessBlock(ctx, testBucket); return err }},
		{"GetOwnershipControls", func() error { _, err := fake.GetOwnershipControls(ctx, testBucket); return err }},
		{"GetLifecycle", func() error { _, err := fake.GetLifecycle(ctx, testBucket); return err }},
		{"GetBucketTags", func() error { _, err := fake.GetBucketTags(ctx, testBucket); return err }},
		{"GetBucketPolicy", func() error { _, err := fake.GetBucketPolicy(ctx, testBucket); return err }},
	}
	for _, read := range reads {
		if err := read.run(); !errors.Is(err, awsapi.ErrNotFound) {
			t.Errorf("%s on an unset bucket = %v, want ErrNotFound", read.method, err)
		}
	}
}

func TestFakeBucketDefaultsMimicAWS(t *testing.T) {
	fake := newBucket()
	ctx := context.Background()

	status, err := fake.GetVersioning(ctx, testBucket)
	if err != nil || status != awsapi.VersioningUnset {
		t.Errorf("GetVersioning = %q, %v; want the unset status", status, err)
	}
	if createErr := fake.CreateBucket(ctx, testBucket, "us-east-1"); !errors.Is(createErr, awsapi.ErrAlreadyExists) {
		t.Errorf("CreateBucket on an existing bucket = %v, want ErrAlreadyExists", createErr)
	}
	if _, headErr := fake.HeadObject(ctx, testBucket, "missing.tfstate", ""); !errors.Is(headErr, awsapi.ErrNotFound) {
		t.Errorf("HeadObject on a missing key = %v, want ErrNotFound", headErr)
	}
	if region, locErr := fake.GetBucketLocation(ctx, testBucket); locErr != nil || region != "us-east-1" {
		t.Errorf("GetBucketLocation = %q, %v; want us-east-1", region, locErr)
	}
	if headErr := fake.HeadBucket(ctx, "unknown-bucket"); !errors.Is(headErr, awsapi.ErrNotFound) {
		t.Errorf("HeadBucket on a missing bucket = %v, want ErrNotFound", headErr)
	}
}

func TestFakeBucketVersioningWriteIsReadBack(t *testing.T) {
	fake := newBucket()
	ctx := context.Background()

	if err := fake.PutVersioning(ctx, testBucket, awsapi.VersioningEnabled); err != nil {
		t.Fatalf("PutVersioning: %v", err)
	}
	status, err := fake.GetVersioning(ctx, testBucket)
	if err != nil || status != awsapi.VersioningEnabled {
		t.Fatalf("GetVersioning = %q, %v; want Enabled", status, err)
	}
	if encErr := fake.PutEncryption(ctx, testBucket, awsapi.Encryption{Algorithm: awsapi.EncryptionAES256}); encErr != nil {
		t.Fatalf("PutEncryption: %v", encErr)
	}
	encryption, err := fake.GetEncryption(ctx, testBucket)
	if err != nil || encryption.Algorithm != awsapi.EncryptionAES256 {
		t.Fatalf("GetEncryption = %+v, %v; want the written encryption", encryption, err)
	}
}

func TestFakeBucketPutObjectIsReadBack(t *testing.T) {
	fake := newVersionedBucket(t)
	ctx := context.Background()

	meta, err := fake.PutObject(ctx, testBucket, "tfstate/prod.tfstate", []byte("state-1"), awsapi.PutOptions{ContentType: "application/json"})
	if err != nil {
		t.Fatalf("PutObject: %v", err)
	}
	if meta.VersionID == "" || meta.ETag == "" || meta.Size != int64(len("state-1")) {
		t.Fatalf("PutObject meta = %+v, want a version, an ETag and the size", meta)
	}
	head, err := fake.HeadObject(ctx, testBucket, "tfstate/prod.tfstate", "")
	if err != nil || head.ETag != meta.ETag || head.VersionID != meta.VersionID {
		t.Fatalf("HeadObject = %+v, %v; want the written object", head, err)
	}
	got, body, err := fake.GetObject(ctx, testBucket, "tfstate/prod.tfstate", "")
	if err != nil || string(body) != "state-1" || got.Size != meta.Size {
		t.Fatalf("GetObject = %+v, %q, %v; want the written body", got, body, err)
	}
}

func TestFakeBucketPutObjectRecordsServerSideEncryption(t *testing.T) {
	fake := &fakes.FakeBucket{}
	fake.SeedBucket(testBucket, "us-east-1")
	opts := awsapi.PutOptions{ServerSideEncryption: awsapi.EncryptionAES256}
	if _, err := fake.PutObject(context.Background(), testBucket, "lock", []byte("body"), opts); err != nil {
		t.Fatalf("PutObject: %v", err)
	}
	if len(fake.Puts) != 1 || fake.Puts[0].Options.ServerSideEncryption != awsapi.EncryptionAES256 {
		t.Errorf("Puts = %+v, want one PutObject with AES256", fake.Puts)
	}
}

func TestFakeBucketPutObjectKeepsEarlierVersions(t *testing.T) {
	fake := newVersionedBucket(t)
	ctx := context.Background()

	first, err := fake.PutObject(ctx, testBucket, "tfstate/prod.tfstate", []byte("state-1"), awsapi.PutOptions{})
	if err != nil {
		t.Fatalf("first PutObject: %v", err)
	}
	second, err := fake.PutObject(ctx, testBucket, "tfstate/prod.tfstate", []byte("state-2"), awsapi.PutOptions{})
	if err != nil {
		t.Fatalf("second PutObject: %v", err)
	}
	if second.VersionID == first.VersionID {
		t.Errorf("second PutObject reused the version %q, want a new one", second.VersionID)
	}
	_, body, err := fake.GetObject(ctx, testBucket, "tfstate/prod.tfstate", first.VersionID)
	if err != nil || string(body) != "state-1" {
		t.Fatalf("GetObject of %s = %q, %v; want the first version", first.VersionID, body, err)
	}
}

func TestFakeBucketPutObjectIfNoneMatchFailsWhenPresent(t *testing.T) {
	fake := newVersionedBucket(t)
	ctx := context.Background()

	opts := awsapi.PutOptions{IfNoneMatch: "*"}
	if _, err := fake.PutObject(ctx, testBucket, "tfstate/prod.tfstate", []byte("first"), opts); err != nil {
		t.Fatalf("PutObject on a missing key: %v", err)
	}
	if _, err := fake.PutObject(ctx, testBucket, "tfstate/prod.tfstate", []byte("second"), opts); !errors.Is(err, awsapi.ErrPreconditionFailed) {
		t.Fatalf("PutObject with IfNoneMatch on an existing key = %v, want ErrPreconditionFailed", err)
	}
}

func TestFakeBucketPutObjectIfMatchReplacesOnlyTheReadETag(t *testing.T) {
	fake := newVersionedBucket(t)
	ctx := context.Background()
	first, err := fake.PutObject(ctx, testBucket, "tfstate/prod.tfstate", []byte("first"), awsapi.PutOptions{})
	if err != nil {
		t.Fatalf("PutObject first: %v", err)
	}

	if _, err := fake.PutObject(ctx, testBucket, "tfstate/prod.tfstate", []byte("second"),
		awsapi.PutOptions{IfMatch: first.ETag}); err != nil {
		t.Fatalf("PutObject with the current ETag: %v", err)
	}
	if _, err := fake.PutObject(ctx, testBucket, "tfstate/prod.tfstate", []byte("third"),
		awsapi.PutOptions{IfMatch: first.ETag}); !errors.Is(err, awsapi.ErrPreconditionFailed) {
		t.Fatalf("PutObject with a stale ETag = %v, want ErrPreconditionFailed", err)
	}
	if _, err := fake.PutObject(ctx, testBucket, "tfstate/missing.tfstate", []byte("body"),
		awsapi.PutOptions{IfMatch: first.ETag}); !errors.Is(err, awsapi.ErrPreconditionFailed) {
		t.Fatalf("PutObject with IfMatch on a missing key = %v, want ErrPreconditionFailed", err)
	}
}

func TestFakeBucketListObjectVersionsReturnsEveryVersion(t *testing.T) {
	fake := newVersionedBucket(t)
	ctx := context.Background()
	for _, body := range []string{"one", "two", "three"} {
		if _, err := fake.PutObject(ctx, testBucket, "tfstate/prod.tfstate", []byte(body), awsapi.PutOptions{}); err != nil {
			t.Fatalf("PutObject %s: %v", body, err)
		}
	}
	if _, err := fake.PutObject(ctx, testBucket, "other.tfstate", []byte("other"), awsapi.PutOptions{}); err != nil {
		t.Fatalf("PutObject other: %v", err)
	}

	versions, err := fake.ListObjectVersions(ctx, testBucket, "tfstate/")
	if err != nil {
		t.Fatalf("ListObjectVersions: %v", err)
	}
	if len(versions) != 3 {
		t.Fatalf("ListObjectVersions returned %d versions, want the three under the prefix: %+v", len(versions), versions)
	}
	latest := 0
	for _, version := range versions {
		assertListedVersion(t, version)
		if version.IsLatest {
			latest++
		}
	}
	if latest != 1 {
		t.Errorf("%d versions are latest, want exactly one", latest)
	}
}

// assertListedVersion checks one entry of the prefix listing.
func assertListedVersion(t *testing.T, version awsapi.ObjectVersion) {
	t.Helper()
	if version.Key != "tfstate/prod.tfstate" {
		t.Errorf("version key = %q, want tfstate/prod.tfstate", version.Key)
	}
	if version.VersionID == "" || version.Size == 0 {
		t.Errorf("version = %+v, want a version ID and a size", version)
	}
}

func TestFakeBucketDeleteObjectsRemovesEveryVersion(t *testing.T) {
	fake := &fakes.FakeBucket{}
	fake.SeedBucket(testBucket, "us-east-1")
	fake.SeedVersioning(testBucket, awsapi.VersioningEnabled)
	for i := range 1005 {
		key := fmt.Sprintf("tfstate/part-%04d", i)
		fake.SeedObjectVersion(testBucket, key, awsapi.ObjectVersion{VersionID: "v1"}, []byte("x"))
	}
	ctx := context.Background()

	versions, err := fake.ListObjectVersions(ctx, testBucket, "")
	if err != nil || len(versions) != 1005 {
		t.Fatalf("ListObjectVersions = %d versions, %v; want 1005", len(versions), err)
	}
	fake.Reset()
	if delErr := fake.DeleteObjects(ctx, testBucket, versions); delErr != nil {
		t.Fatalf("DeleteObjects: %v", delErr)
	}
	if len(fake.Calls) != 1 || !strings.HasPrefix(fake.Calls[0], "DeleteObjects "+testBucket) {
		t.Errorf("Calls = %v, want one recorded DeleteObjects call", fake.Calls)
	}
	if !slices.Contains(fake.MutatingCalls(), fake.Calls[0]) {
		t.Errorf("MutatingCalls() = %v, want it to contain %q", fake.MutatingCalls(), fake.Calls[0])
	}
	left, err := fake.ListObjectVersions(ctx, testBucket, "")
	if err != nil || len(left) != 0 {
		t.Fatalf("versions left after DeleteObjects = %d, %v; want none", len(left), err)
	}
}

func TestFakeBucketDeleteObjectAndBucket(t *testing.T) {
	fake := newVersionedBucket(t)
	ctx := context.Background()
	meta, err := fake.PutObject(ctx, testBucket, "state.tfstate", []byte("body"), awsapi.PutOptions{})
	if err != nil {
		t.Fatalf("PutObject: %v", err)
	}
	if err := fake.DeleteBucket(ctx, testBucket); !errors.Is(err, awsapi.ErrConflict) {
		t.Fatalf("DeleteBucket on a non-empty bucket = %v, want ErrConflict", err)
	}
	if err := fake.DeleteObject(ctx, testBucket, "state.tfstate", meta.VersionID); err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	if _, err := fake.HeadObject(ctx, testBucket, "state.tfstate", meta.VersionID); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("HeadObject after DeleteObject = %v, want ErrNotFound", err)
	}
	if err := fake.DeleteBucket(ctx, testBucket); err != nil {
		t.Fatalf("DeleteBucket on an empty bucket: %v", err)
	}
	if err := fake.DeleteBucket(ctx, testBucket); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("DeleteBucket on a missing bucket = %v, want ErrNotFound", err)
	}
}

func TestFakeBucketRecordsEveryPortMethod(t *testing.T) {
	fake, versions := seededRecorderBucket(t)
	steps := bucketRecorderSteps(fake, versions)
	if len(steps) != 24 {
		t.Fatalf("the recorder test covers %d methods, want the 24 of BucketAPI", len(steps))
	}
	assertOneCallPerStep(t, &fake.Recorder, steps)
}

// seededRecorderBucket seeds every feature the port reads, so each call of the
// recorder test succeeds.
func seededRecorderBucket(t *testing.T) (*fakes.FakeBucket, []awsapi.ObjectVersion) {
	t.Helper()
	fake := &fakes.FakeBucket{}
	fake.SeedBucket(testBucket, "us-east-1")
	fake.SeedBucket("empty-bucket", "us-east-1")
	fake.SeedEncryption(testBucket, awsapi.Encryption{Algorithm: awsapi.EncryptionAES256})
	fake.SeedPublicAccessBlock(testBucket, awsapi.PublicAccessBlock{BlockPublicACLs: true})
	fake.SeedOwnershipControls(testBucket, awsapi.OwnershipControls{ObjectOwnership: awsapi.OwnershipBucketOwnerEnforced})
	fake.SeedPolicy(testBucket, `{"Version":"2012-10-17"}`)
	fake.SeedLifecycle(testBucket, awsapi.LifecycleRules{AbortIncompleteMultipartUploadDays: 7})
	fake.SeedTags(testBucket, map[string]string{"env": "prod"})
	fake.SeedVersioning(testBucket, awsapi.VersioningEnabled)
	fake.SeedObject(testBucket, "state.tfstate", []byte("body"))
	versions, err := fake.ListObjectVersions(context.Background(), testBucket, "")
	if err != nil {
		t.Fatalf("ListObjectVersions: %v", err)
	}
	fake.Reset()
	return fake, versions
}

// bucketRecorderSteps calls every BucketAPI method once.
func bucketRecorderSteps(fake *fakes.FakeBucket, versions []awsapi.ObjectVersion) []recorderStep {
	ctx := context.Background()
	return []recorderStep{
		{"HeadBucket", func() error { return fake.HeadBucket(ctx, testBucket) }},
		{"CreateBucket", func() error { return fake.CreateBucket(ctx, "fresh-bucket", "us-east-1") }},
		{"GetVersioning", func() error { _, err := fake.GetVersioning(ctx, testBucket); return err }},
		{"PutVersioning", func() error { return fake.PutVersioning(ctx, testBucket, awsapi.VersioningEnabled) }},
		{"GetEncryption", func() error { _, err := fake.GetEncryption(ctx, testBucket); return err }},
		{"PutEncryption", func() error {
			return fake.PutEncryption(ctx, testBucket, awsapi.Encryption{Algorithm: awsapi.EncryptionKMS})
		}},
		{"GetPublicAccessBlock", func() error { _, err := fake.GetPublicAccessBlock(ctx, testBucket); return err }},
		{"PutPublicAccessBlock", func() error {
			return fake.PutPublicAccessBlock(ctx, testBucket, awsapi.PublicAccessBlock{BlockPublicACLs: true})
		}},
		{"GetOwnershipControls", func() error { _, err := fake.GetOwnershipControls(ctx, testBucket); return err }},
		{"PutOwnershipControls", func() error {
			return fake.PutOwnershipControls(ctx, testBucket, awsapi.OwnershipControls{ObjectOwnership: awsapi.OwnershipBucketOwnerEnforced})
		}},
		{"GetBucketPolicy", func() error { _, err := fake.GetBucketPolicy(ctx, testBucket); return err }},
		{"PutBucketPolicy", func() error { return fake.PutBucketPolicy(ctx, testBucket, `{"Version":"2012-10-17"}`) }},
		{"GetLifecycle", func() error { _, err := fake.GetLifecycle(ctx, testBucket); return err }},
		{"PutLifecycle", func() error {
			return fake.PutLifecycle(ctx, testBucket, awsapi.LifecycleRules{AbortIncompleteMultipartUploadDays: 7})
		}},
		{"GetBucketTags", func() error { _, err := fake.GetBucketTags(ctx, testBucket); return err }},
		{"PutBucketTags", func() error { return fake.PutBucketTags(ctx, testBucket, map[string]string{"env": "prod"}) }},
		{"GetBucketLocation", func() error { _, err := fake.GetBucketLocation(ctx, testBucket); return err }},
		{"HeadObject", func() error { _, err := fake.HeadObject(ctx, testBucket, "state.tfstate", ""); return err }},
		{"GetObject", func() error { _, _, err := fake.GetObject(ctx, testBucket, "state.tfstate", ""); return err }},
		{"PutObject", func() error {
			_, err := fake.PutObject(ctx, testBucket, "fresh.tfstate", []byte("body"), awsapi.PutOptions{})
			return err
		}},
		{"DeleteObject", func() error { return fake.DeleteObject(ctx, testBucket, "fresh.tfstate", "") }},
		{"ListObjectVersions", func() error { _, err := fake.ListObjectVersions(ctx, testBucket, ""); return err }},
		{"DeleteObjects", func() error { return fake.DeleteObjects(ctx, testBucket, versions) }},
		{"DeleteBucket", func() error { return fake.DeleteBucket(ctx, "empty-bucket") }},
	}
}
