package tree

import (
	"context"
	"io"
	"strings"

	"github.com/standards-lab/blobfs"
)

type discardStore struct{}

func (discardStore) ValidateKey(string) error { return nil }

func (discardStore) PutObject(_ context.Context, key string, body io.Reader, contentType string, _ int64) (blobfs.Object, error) {
	size, err := io.Copy(io.Discard, body)
	return blobfs.Object{Size: size, ContentType: contentType, ETag: key}, err
}

func (discardStore) DeleteObject(context.Context, string) error { return nil }

type clearingStore struct {
	clear func(ctx context.Context, fileID string) error
}

func (s clearingStore) DeleteObject(ctx context.Context, key string) error {
	fileID, _, _ := strings.Cut(key, "/")
	return s.clear(ctx, fileID)
}
