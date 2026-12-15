package awsapi

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// xmlStubClient answers every S3 request with the canned XML of pages, one
// page per request, and records the query string of each request so a test can
// assert pagination. The S3 SDK parses the XML itself, which is exactly the
// path this test guards: aws-sdk-go-v2/service/s3 v1.119.0 collapsed
// interleaved <Version>/<DeleteMarker> elements down to one of each.
type xmlStubClient struct {
	pages     []string
	queries   []string
	pageIndex int
}

func (c *xmlStubClient) Do(req *http.Request) (*http.Response, error) {
	c.queries = append(c.queries, req.URL.RawQuery)
	page := ""
	if c.pageIndex < len(c.pages) {
		page = c.pages[c.pageIndex]
	}
	c.pageIndex++
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Header:     http.Header{"Content-Type": []string{"application/xml"}},
		Body:       io.NopCloser(strings.NewReader(page)),
		Request:    req,
	}, nil
}

// newStubRealBucket builds a RealBucket over an S3 client backed by the stub.
func newStubRealBucket(t *testing.T, stub *xmlStubClient) *RealBucket {
	t.Helper()
	cfg := aws.Config{
		Region:      "us-east-1",
		Credentials: credentials.NewStaticCredentialsProvider("AKID", "SECRET", ""),
		HTTPClient:  stub,
	}
	return &RealBucket{client: s3.NewFromConfig(cfg)}
}

// versionsPageOne interleaves a live version, a delete marker and another live
// version of the state key before a sibling .tflock key, the way S3 lists one
// key's versions and delete markers together, and is truncated with markers.
const versionsPageOne = `<?xml version="1.0" encoding="UTF-8"?>
<ListVersionsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
<Name>linia-tfstate-454334563305</Name>
<Prefix>linia/dev/terraform.tfstate</Prefix>
<KeyMarker></KeyMarker>
<VersionIdMarker></VersionIdMarker>
<MaxKeys>1000</MaxKeys>
<IsTruncated>true</IsTruncated>
<NextKeyMarker>linia/dev/terraform.tfstate</NextKeyMarker>
<NextVersionIdMarker>v2</NextVersionIdMarker>
<Version>
<Key>linia/dev/terraform.tfstate</Key>
<VersionId>v1</VersionId>
<IsLatest>true</IsLatest>
<LastModified>2026-12-15T15:06:09.000Z</LastModified>
<ETag>&quot;etag1&quot;</ETag>
<Size>268362</Size>
<StorageClass>STANDARD</StorageClass>
</Version>
<DeleteMarker>
<Key>linia/dev/terraform.tfstate</Key>
<VersionId>m1</VersionId>
<IsLatest>false</IsLatest>
<LastModified>2026-12-15T14:40:00.000Z</LastModified>
<Owner><ID>ownerid</ID></Owner>
</DeleteMarker>
<Version>
<Key>linia/dev/terraform.tfstate</Key>
<VersionId>v2</VersionId>
<IsLatest>false</IsLatest>
<LastModified>2026-12-15T14:33:40.000Z</LastModified>
<ETag>&quot;etag2&quot;</ETag>
<Size>261195</Size>
<StorageClass>STANDARD</StorageClass>
</Version>
<Version>
<Key>linia/dev/terraform.tfstate.tflock</Key>
<VersionId>l1</VersionId>
<IsLatest>true</IsLatest>
<LastModified>2026-12-15T15:06:09.000Z</LastModified>
<ETag>&quot;etag3&quot;</ETag>
<Size>247</Size>
<StorageClass>STANDARD</StorageClass>
</Version>
</ListVersionsResult>`

// versionsPageTwo carries the rest of the state key's history and one more
// delete marker, interleaved again.
const versionsPageTwo = `<?xml version="1.0" encoding="UTF-8"?>
<ListVersionsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
<Name>linia-tfstate-454334563305</Name>
<Prefix>linia/dev/terraform.tfstate</Prefix>
<KeyMarker>linia/dev/terraform.tfstate</KeyMarker>
<VersionIdMarker>v2</VersionIdMarker>
<MaxKeys>1000</MaxKeys>
<IsTruncated>false</IsTruncated>
<Version>
<Key>linia/dev/terraform.tfstate</Key>
<VersionId>v3</VersionId>
<IsLatest>false</IsLatest>
<LastModified>2026-12-15T13:02:24.000Z</LastModified>
<ETag>&quot;etag4&quot;</ETag>
<Size>266969</Size>
<StorageClass>STANDARD</StorageClass>
</Version>
<DeleteMarker>
<Key>linia/dev/terraform.tfstate</Key>
<VersionId>m2</VersionId>
<IsLatest>false</IsLatest>
<LastModified>2026-12-15T13:02:20.000Z</LastModified>
<Owner><ID>ownerid</ID></Owner>
</DeleteMarker>
</ListVersionsResult>`

// TestRealBucketListObjectVersionsKeepsEveryInterleavedEntry pins ST-004: the
// SDK must return every live version and delete marker of a key even when S3
// interleaves them and a sibling .tflock key shares the prefix. Version
// v1.119.0 of the SDK deserializer dropped all but the last of each kind.
func TestRealBucketListObjectVersionsKeepsEveryInterleavedEntry(t *testing.T) {
	stub := &xmlStubClient{pages: []string{versionsPageOne, versionsPageTwo}}
	bucket := newStubRealBucket(t, stub)

	got, err := bucket.ListObjectVersions(context.Background(), "linia-tfstate-454334563305", "linia/dev/terraform.tfstate")
	if err != nil {
		t.Fatalf("ListObjectVersions: %v", err)
	}

	liveState := 0
	markers := 0
	for _, version := range got {
		if version.Key != "linia/dev/terraform.tfstate" {
			continue
		}
		if version.DeleteMarker {
			markers++
			continue
		}
		liveState++
	}
	if liveState != 3 || markers != 2 {
		t.Errorf("state key live versions = %d, delete markers = %d; want 3 and 2 (entries: %+v)", liveState, markers, got)
	}
	if len(got) != 6 {
		t.Errorf("total entries = %d; want 6 (four on page one including the .tflock version, two on page two)", len(got))
	}
	if len(stub.queries) != 2 {
		t.Errorf("requests = %d; want 2 pages (%v)", len(stub.queries), stub.queries)
	}
	if len(stub.queries) == 2 && (!strings.Contains(stub.queries[1], "key-marker=") || !strings.Contains(stub.queries[1], "version-id-marker=")) {
		t.Errorf("second request query %q does not carry the pagination markers", stub.queries[1])
	}
}

// TestRealBucketListObjectVersionsConvertsEntries checks the value mapping of
// a live version and a delete marker parsed from the SDK response.
func TestRealBucketListObjectVersionsConvertsEntries(t *testing.T) {
	stub := &xmlStubClient{pages: []string{versionsPageOne}}
	got, err := newStubRealBucket(t, stub).ListObjectVersions(context.Background(), "linia-tfstate-454334563305", "linia/dev/terraform.tfstate")
	if err != nil {
		t.Fatalf("ListObjectVersions: %v", err)
	}
	if len(got) == 0 {
		t.Fatal("no entries returned")
	}
	assertFirstStateVersion(t, got[0])
	assertDeleteMarkerPresent(t, got, "m1")
}

// assertFirstStateVersion checks the converted fields of the newest state
// version in the fixture.
func assertFirstStateVersion(t *testing.T, first ObjectVersion) {
	t.Helper()
	if first.Key != "linia/dev/terraform.tfstate" || first.VersionID != "v1" || !first.IsLatest || first.Size != 268362 || first.DeleteMarker {
		t.Errorf("first entry = %+v", first)
	}
	if first.LastModified.UTC().Format("2006-01-02T15:04:05") != "2026-12-15T15:06:09" {
		t.Errorf("first LastModified = %v", first.LastModified)
	}
}

// assertDeleteMarkerPresent checks that the delete marker with id is present.
func assertDeleteMarkerPresent(t *testing.T, versions []ObjectVersion, id string) {
	t.Helper()
	for _, version := range versions {
		if version.DeleteMarker && version.VersionID == id {
			return
		}
	}
	t.Errorf("delete marker %s missing from %+v", id, versions)
}
