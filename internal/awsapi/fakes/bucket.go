package fakes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
)

// nullVersionID is the version ID S3 reports for an object of an unversioned
// bucket.
const nullVersionID = "null"

// FakeBucket is an in-memory BucketAPI that mimics S3 closely enough for the
// safety tests: an unset policy, encryption, public access block, ownership
// setting, lifecycle configuration or tag set answers ErrNotFound, a second
// CreateBucket answers ErrAlreadyExists, a missing key answers ErrNotFound and
// a bucket that still holds objects answers ErrConflict on delete.
type FakeBucket struct {
	Recorder
	ErrorInjector
	buckets  map[string]*fakeBucket
	features map[string]map[BucketFeature]bool
	// Puts keeps every PutObject call with its options, even after the stored
	// version is deleted, so a test can inspect how the setup lock was written.
	Puts []PutRecord
}

// PutRecord is one PutObject call the fake received with the options it
// carried.
type PutRecord struct {
	Bucket  string
	Key     string
	Options awsapi.PutOptions
}

// fakeBucket is the stored state of one bucket.
type fakeBucket struct {
	region       string
	versioning   awsapi.VersioningStatus
	encryption   *awsapi.Encryption
	publicAccess *awsapi.PublicAccessBlock
	ownership    *awsapi.OwnershipControls
	policy       *string
	lifecycle    *awsapi.LifecycleRules
	tags         map[string]string
	objects      map[string][]*fakeObject
	nextVersion  int
}

// fakeObject is one stored object version with its body.
type fakeObject struct {
	version awsapi.ObjectVersion
	body    []byte
}

// SeedBucket adds a bucket in region without recording a call. It creates the
// bucket when it is missing and updates the region when it already exists.
func (f *FakeBucket) SeedBucket(bucket, region string) {
	if f.buckets == nil {
		f.buckets = map[string]*fakeBucket{}
	}
	if existing, ok := f.buckets[bucket]; ok {
		if region != "" {
			existing.region = region
		}
		return
	}
	f.buckets[bucket] = &fakeBucket{region: regionOrDefault(region), objects: map[string][]*fakeObject{}}
}

// SeedVersioning sets the versioning status of a bucket, creating it when it is
// missing.
func (f *FakeBucket) SeedVersioning(bucket string, status awsapi.VersioningStatus) {
	f.seed(bucket).versioning = status
}

// SeedPolicy sets the bucket policy, so a read no longer answers ErrNotFound.
func (f *FakeBucket) SeedPolicy(bucket, policy string) {
	f.seed(bucket).policy = &policy
}

// SeedEncryption sets the default encryption of a bucket.
func (f *FakeBucket) SeedEncryption(bucket string, encryption awsapi.Encryption) {
	f.seed(bucket).encryption = &encryption
}

// SeedPublicAccessBlock sets the Block Public Access settings of a bucket.
func (f *FakeBucket) SeedPublicAccessBlock(bucket string, block awsapi.PublicAccessBlock) {
	f.seed(bucket).publicAccess = &block
}

// SeedOwnershipControls sets the object ownership settings of a bucket.
func (f *FakeBucket) SeedOwnershipControls(bucket string, controls awsapi.OwnershipControls) {
	f.seed(bucket).ownership = &controls
}

// SeedLifecycle sets the lifecycle rules of a bucket.
func (f *FakeBucket) SeedLifecycle(bucket string, rules awsapi.LifecycleRules) {
	f.seed(bucket).lifecycle = &rules
}

// SeedTags sets the tag set of a bucket.
func (f *FakeBucket) SeedTags(bucket string, tags map[string]string) {
	f.seed(bucket).tags = copyTags(tags)
}

// SeedObject stores body as the newest version of key and returns its metadata.
func (f *FakeBucket) SeedObject(bucket, key string, body []byte) awsapi.ObjectMeta {
	stored := f.seed(bucket)
	copied := append([]byte(nil), body...)
	object := stored.store(key, &fakeObject{
		version: awsapi.ObjectVersion{
			Key:          key,
			VersionID:    stored.newVersionID(),
			ETag:         etagOf(copied),
			Size:         int64(len(copied)),
			LastModified: time.Now().UTC(),
		},
		body: copied,
	})
	return object.meta()
}

// SeedObjectVersion stores one explicit version of key. Key, ETag, size and
// last-modified time are taken from the arguments or derived from body when
// they are empty; IsLatest is computed on read.
func (f *FakeBucket) SeedObjectVersion(bucket, key string, version awsapi.ObjectVersion, body []byte) {
	stored := f.seed(bucket)
	copied := append([]byte(nil), body...)
	version.Key = key
	if version.LastModified.IsZero() {
		version.LastModified = time.Now().UTC()
	}
	if !version.DeleteMarker {
		version.Size = int64(len(copied))
		if version.ETag == "" {
			version.ETag = etagOf(copied)
		}
	}
	stored.store(key, &fakeObject{version: version, body: copied})
}

// HeadBucket reports whether the bucket exists.
func (f *FakeBucket) HeadBucket(ctx context.Context, bucket string) error {
	f.Record("HeadBucket", bucket)
	if err := f.injected("HeadBucket"); err != nil {
		return err
	}
	_, err := f.bucket(bucket)
	return err
}

// CreateBucket creates a bucket, answering ErrAlreadyExists when it is taken.
func (f *FakeBucket) CreateBucket(ctx context.Context, bucket, region string) error {
	f.Record("CreateBucket", bucket)
	if err := f.injected("CreateBucket"); err != nil {
		return err
	}
	if _, exists := f.buckets[bucket]; exists {
		return awsapi.ErrAlreadyExists
	}
	f.SeedBucket(bucket, region)
	return nil
}

// GetVersioning returns the versioning status of the bucket, unset by default.
func (f *FakeBucket) GetVersioning(ctx context.Context, bucket string) (awsapi.VersioningStatus, error) {
	f.Record("GetVersioning", bucket)
	if err := f.injected("GetVersioning"); err != nil {
		return awsapi.VersioningUnset, err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return awsapi.VersioningUnset, err
	}
	return stored.versioning, nil
}

// PutVersioning sets the versioning status of the bucket.
func (f *FakeBucket) PutVersioning(ctx context.Context, bucket string, status awsapi.VersioningStatus) error {
	f.Record("PutVersioning", bucket)
	if err := f.injected("PutVersioning"); err != nil {
		return err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return err
	}
	stored.versioning = status
	return nil
}

// GetEncryption returns the default encryption of the bucket.
func (f *FakeBucket) GetEncryption(ctx context.Context, bucket string) (awsapi.Encryption, error) {
	f.Record("GetEncryption", bucket)
	if err := f.injected("GetEncryption"); err != nil {
		return awsapi.Encryption{}, err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return awsapi.Encryption{}, err
	}
	if stored.encryption == nil {
		return awsapi.Encryption{}, awsapi.ErrNotFound
	}
	return *stored.encryption, nil
}

// PutEncryption sets the default encryption of the bucket.
func (f *FakeBucket) PutEncryption(ctx context.Context, bucket string, encryption awsapi.Encryption) error {
	f.Record("PutEncryption", bucket)
	if err := f.injected("PutEncryption"); err != nil {
		return err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return err
	}
	stored.encryption = &encryption
	return nil
}

// GetPublicAccessBlock returns the Block Public Access settings of the bucket.
func (f *FakeBucket) GetPublicAccessBlock(ctx context.Context, bucket string) (awsapi.PublicAccessBlock, error) {
	f.Record("GetPublicAccessBlock", bucket)
	if err := f.injected("GetPublicAccessBlock"); err != nil {
		return awsapi.PublicAccessBlock{}, err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return awsapi.PublicAccessBlock{}, err
	}
	if stored.publicAccess == nil {
		return awsapi.PublicAccessBlock{}, awsapi.ErrNotFound
	}
	return *stored.publicAccess, nil
}

// PutPublicAccessBlock sets the Block Public Access settings of the bucket.
func (f *FakeBucket) PutPublicAccessBlock(ctx context.Context, bucket string, block awsapi.PublicAccessBlock) error {
	f.Record("PutPublicAccessBlock", bucket)
	if err := f.injected("PutPublicAccessBlock"); err != nil {
		return err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return err
	}
	stored.publicAccess = &block
	return nil
}

// GetOwnershipControls returns the object ownership settings of the bucket.
func (f *FakeBucket) GetOwnershipControls(ctx context.Context, bucket string) (awsapi.OwnershipControls, error) {
	f.Record("GetOwnershipControls", bucket)
	if err := f.injected("GetOwnershipControls"); err != nil {
		return awsapi.OwnershipControls{}, err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return awsapi.OwnershipControls{}, err
	}
	if stored.ownership == nil {
		return awsapi.OwnershipControls{}, awsapi.ErrNotFound
	}
	return *stored.ownership, nil
}

// PutOwnershipControls sets the object ownership settings of the bucket.
func (f *FakeBucket) PutOwnershipControls(ctx context.Context, bucket string, controls awsapi.OwnershipControls) error {
	f.Record("PutOwnershipControls", bucket)
	if err := f.injected("PutOwnershipControls"); err != nil {
		return err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return err
	}
	stored.ownership = &controls
	return nil
}

// GetBucketPolicy returns the bucket policy, or ErrNotFound when it is unset.
func (f *FakeBucket) GetBucketPolicy(ctx context.Context, bucket string) (string, error) {
	f.Record("GetBucketPolicy", bucket)
	if err := f.injected("GetBucketPolicy"); err != nil {
		return "", err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return "", err
	}
	if stored.policy == nil {
		return "", awsapi.ErrNotFound
	}
	return *stored.policy, nil
}

// PutBucketPolicy replaces the bucket policy.
func (f *FakeBucket) PutBucketPolicy(ctx context.Context, bucket, policy string) error {
	f.Record("PutBucketPolicy", bucket)
	if err := f.injected("PutBucketPolicy"); err != nil {
		return err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return err
	}
	stored.policy = &policy
	return nil
}

// GetLifecycle returns the lifecycle rules of the bucket.
func (f *FakeBucket) GetLifecycle(ctx context.Context, bucket string) (awsapi.LifecycleRules, error) {
	f.Record("GetLifecycle", bucket)
	if err := f.injected("GetLifecycle"); err != nil {
		return awsapi.LifecycleRules{}, err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return awsapi.LifecycleRules{}, err
	}
	if stored.lifecycle == nil {
		return awsapi.LifecycleRules{}, awsapi.ErrNotFound
	}
	return *stored.lifecycle, nil
}

// PutLifecycle replaces the lifecycle rules of the bucket.
func (f *FakeBucket) PutLifecycle(ctx context.Context, bucket string, rules awsapi.LifecycleRules) error {
	f.Record("PutLifecycle", bucket)
	if err := f.injected("PutLifecycle"); err != nil {
		return err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return err
	}
	stored.lifecycle = &rules
	return nil
}

// GetBucketTags returns the tag set of the bucket.
func (f *FakeBucket) GetBucketTags(ctx context.Context, bucket string) (map[string]string, error) {
	f.Record("GetBucketTags", bucket)
	if err := f.injected("GetBucketTags"); err != nil {
		return nil, err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return nil, err
	}
	if stored.tags == nil {
		return nil, awsapi.ErrNotFound
	}
	return copyTags(stored.tags), nil
}

// PutBucketTags replaces the tag set of the bucket.
func (f *FakeBucket) PutBucketTags(ctx context.Context, bucket string, tags map[string]string) error {
	f.Record("PutBucketTags", bucket)
	if err := f.injected("PutBucketTags"); err != nil {
		return err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return err
	}
	stored.tags = copyTags(tags)
	return nil
}

// GetBucketLocation returns the region of the bucket.
func (f *FakeBucket) GetBucketLocation(ctx context.Context, bucket string) (string, error) {
	f.Record("GetBucketLocation", bucket)
	if err := f.injected("GetBucketLocation"); err != nil {
		return "", err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return "", err
	}
	return stored.region, nil
}

// HeadObject returns the metadata of one object version.
func (f *FakeBucket) HeadObject(ctx context.Context, bucket, key, versionID string) (awsapi.ObjectMeta, error) {
	f.Record("HeadObject", bucket, key)
	if err := f.injected("HeadObject"); err != nil {
		return awsapi.ObjectMeta{}, err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return awsapi.ObjectMeta{}, err
	}
	object, err := stored.selectVersion(key, versionID)
	if err != nil {
		return awsapi.ObjectMeta{}, err
	}
	return object.meta(), nil
}

// GetObject returns the metadata and a copy of the body of one object version.
func (f *FakeBucket) GetObject(ctx context.Context, bucket, key, versionID string) (awsapi.ObjectMeta, []byte, error) {
	f.Record("GetObject", bucket, key)
	if err := f.injected("GetObject"); err != nil {
		return awsapi.ObjectMeta{}, nil, err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return awsapi.ObjectMeta{}, nil, err
	}
	object, err := stored.selectVersion(key, versionID)
	if err != nil {
		return awsapi.ObjectMeta{}, nil, err
	}
	return object.meta(), append([]byte(nil), object.body...), nil
}

// PutObject stores a new version and returns its metadata. IfNoneMatch fails
// with ErrPreconditionFailed when the key already exists or its ETag matches;
// IfMatch fails with ErrPreconditionFailed when the key is missing or its ETag
// differs from the one the caller read.
func (f *FakeBucket) PutObject(ctx context.Context, bucket, key string, body []byte, opts awsapi.PutOptions) (awsapi.ObjectMeta, error) {
	f.Record("PutObject", bucket, key)
	if err := f.injected("PutObject"); err != nil {
		return awsapi.ObjectMeta{}, err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return awsapi.ObjectMeta{}, err
	}
	f.Puts = append(f.Puts, PutRecord{Bucket: bucket, Key: key, Options: opts})
	current, currentErr := stored.selectVersion(key, "")
	if opts.IfNoneMatch != "" && currentErr == nil {
		if opts.IfNoneMatch == "*" || opts.IfNoneMatch == current.version.ETag {
			return awsapi.ObjectMeta{}, awsapi.ErrPreconditionFailed
		}
	}
	if opts.IfMatch != "" && (currentErr != nil || current.version.ETag != opts.IfMatch) {
		return awsapi.ObjectMeta{}, awsapi.ErrPreconditionFailed
	}
	copied := append([]byte(nil), body...)
	object := stored.store(key, &fakeObject{
		version: awsapi.ObjectVersion{
			Key:          key,
			VersionID:    stored.newVersionID(),
			ETag:         etagOf(copied),
			Size:         int64(len(copied)),
			LastModified: time.Now().UTC(),
		},
		body: copied,
	})
	return object.meta(), nil
}

// DeleteObject removes one version, or the whole key when versionID is empty,
// leaving a delete marker on a versioned bucket.
func (f *FakeBucket) DeleteObject(ctx context.Context, bucket, key, versionID string) error {
	f.Record("DeleteObject", bucket, key)
	if err := f.injected("DeleteObject"); err != nil {
		return err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return err
	}
	stored.deleteVersion(key, versionID)
	return nil
}

// ListObjectVersions returns every version under prefix, oldest first, with
// IsLatest set on the newest entry of each key.
func (f *FakeBucket) ListObjectVersions(ctx context.Context, bucket, prefix string) ([]awsapi.ObjectVersion, error) {
	f.Record("ListObjectVersions", bucket, prefix)
	if err := f.injected("ListObjectVersions"); err != nil {
		return nil, err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return nil, err
	}
	return stored.listVersions(prefix), nil
}

// DeleteObjects removes the versions in batches of at most 1000 keys, the way
// the real adapter splits its requests, and records a single call.
func (f *FakeBucket) DeleteObjects(ctx context.Context, bucket string, versions []awsapi.ObjectVersion) error {
	f.Record("DeleteObjects", bucket)
	if err := f.injected("DeleteObjects"); err != nil {
		return err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return err
	}
	for start := 0; start < len(versions); start += deleteBatchSize {
		end := min(start+deleteBatchSize, len(versions))
		f.deleteBatch(stored, versions[start:end])
	}
	return nil
}

// deleteBatch removes one batch of versions.
func (f *FakeBucket) deleteBatch(stored *fakeBucket, versions []awsapi.ObjectVersion) {
	for _, version := range versions {
		stored.deleteVersion(version.Key, version.VersionID)
	}
}

// DeleteBucket removes an empty bucket, answering ErrConflict while it still
// holds objects.
func (f *FakeBucket) DeleteBucket(ctx context.Context, bucket string) error {
	f.Record("DeleteBucket", bucket)
	if err := f.injected("DeleteBucket"); err != nil {
		return err
	}
	stored, err := f.bucket(bucket)
	if err != nil {
		return err
	}
	if len(stored.objects) > 0 {
		return awsapi.ErrConflict
	}
	delete(f.buckets, bucket)
	return nil
}

// deleteBatchSize mirrors the batch S3 accepts in one DeleteObjects call.
const deleteBatchSize = 1000

// seed returns the bucket, creating it in the default region when it is
// missing.
func (f *FakeBucket) seed(bucket string) *fakeBucket {
	f.SeedBucket(bucket, "")
	return f.buckets[bucket]
}

// bucket returns the stored bucket, or ErrNotFound.
func (f *FakeBucket) bucket(name string) (*fakeBucket, error) {
	stored, ok := f.buckets[name]
	if !ok {
		return nil, awsapi.ErrNotFound
	}
	return stored, nil
}

// store appends a version of key.
func (b *fakeBucket) store(key string, object *fakeObject) *fakeObject {
	if b.objects == nil {
		b.objects = map[string][]*fakeObject{}
	}
	b.objects[key] = append(b.objects[key], object)
	return object
}

// newVersionID returns the ID S3 would give the next written object: a counter
// on a versioned bucket, "null" otherwise.
func (b *fakeBucket) newVersionID() string {
	if b.versioning != awsapi.VersioningEnabled {
		return nullVersionID
	}
	b.nextVersion++
	return fmt.Sprintf("v%d", b.nextVersion)
}

// selectVersion returns one version of key; an empty versionID selects the
// newest one and answers ErrNotFound when that newest entry is a delete marker.
func (b *fakeBucket) selectVersion(key, versionID string) (*fakeObject, error) {
	versions := b.objects[key]
	if len(versions) == 0 {
		return nil, awsapi.ErrNotFound
	}
	if versionID == "" {
		latest := versions[len(versions)-1]
		if latest.version.DeleteMarker {
			return nil, awsapi.ErrNotFound
		}
		return latest, nil
	}
	for _, version := range versions {
		if version.version.VersionID == versionID {
			return version, nil
		}
	}
	return nil, awsapi.ErrNotFound
}

// deleteVersion removes one version, or the whole key when versionID is empty
// and the bucket is not versioned, or leaves a delete marker when it is.
func (b *fakeBucket) deleteVersion(key, versionID string) {
	versions := b.objects[key]
	switch {
	case versionID != "":
		kept := make([]*fakeObject, 0, len(versions))
		for _, version := range versions {
			if version.version.VersionID != versionID {
				kept = append(kept, version)
			}
		}
		b.setVersions(key, kept)
	case b.versioning == awsapi.VersioningEnabled:
		b.store(key, &fakeObject{version: awsapi.ObjectVersion{
			Key:          key,
			VersionID:    b.newVersionID(),
			DeleteMarker: true,
			LastModified: time.Now().UTC(),
		}})
	default:
		delete(b.objects, key)
	}
}

// setVersions replaces the versions of key, dropping the key when none is left.
func (b *fakeBucket) setVersions(key string, versions []*fakeObject) {
	if len(versions) == 0 {
		delete(b.objects, key)
		return
	}
	b.objects[key] = versions
}

// listVersions returns the versions of every key under prefix, sorted by key
// and oldest first.
func (b *fakeBucket) listVersions(prefix string) []awsapi.ObjectVersion {
	keys := make([]string, 0, len(b.objects))
	for key := range b.objects {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	out := make([]awsapi.ObjectVersion, 0, len(keys))
	for _, key := range keys {
		versions := b.objects[key]
		newest := len(versions) - 1
		for index, object := range versions {
			version := object.version
			version.IsLatest = index == newest
			out = append(out, version)
		}
	}
	return out
}

// meta returns the metadata of a stored object.
func (o *fakeObject) meta() awsapi.ObjectMeta {
	return awsapi.ObjectMeta{
		VersionID:    o.version.VersionID,
		ETag:         o.version.ETag,
		Size:         o.version.Size,
		LastModified: o.version.LastModified,
	}
}

// etagOf returns an MD5-shaped ETag of a body, the way S3 does.
func etagOf(body []byte) string {
	sum := sha256.Sum256(body)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}
