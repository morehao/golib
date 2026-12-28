package local

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"os"
)

// ---------- helpers ----------

func computeETag(dataPath string) (string, int64, error) {
	return computeETagContext(context.Background(), dataPath)
}

func computeETagContext(ctx context.Context, dataPath string) (string, int64, error) {
	f, err := os.Open(dataPath)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := md5.New()
	n, err := copyStream(ctx, h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
