package filestore

import (
	"io"
	"time"

	"github.com/morehao/golib/storage"
)

type File struct {
	ID                string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	BlobID            string
	MultipartUploadID string
	Name              string
	MimeType          string
	Status            FileStatus
	Scene             string
	ContentHash       string
	Size              int64
	StorageURI        string
}

type UploadRequest struct {
	ContentHash string
	Name        string
	Size        int64
	MimeType    string
	Reader      io.Reader
	Scene       string
}

type CreateMultipartUploadRequest struct {
	ContentHash string
	Name        string
	Size        int64
	MimeType    string
	Scene       string
}

type CompleteMultipartUploadRequest struct {
	ID    string
	Parts []storage.PartInfo
}

// UploadByHashRequest describes a new reference to verified content.
type UploadByHashRequest struct {
	ContentHash string
	Name        string
	MimeType    string
	Scene       string
	Size        int64
}
