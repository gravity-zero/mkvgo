package commands

import (
	"context"
	"errors"
	"io"
	"testing"
)

// An s3:// source opened with a context stops reading when that context ends.
func TestS3HybridReadsEndWithTheContext(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "id")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_ENDPOINT_URL", "http://s3.invalid")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f, err := s3Hybrid().DoOpenContext(ctx, "s3://bucket/o.bin")
	if err == nil {
		defer f.Close()
		_, err = io.ReadAll(f)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled context: err = %v, want context.Canceled", err)
	}
}
