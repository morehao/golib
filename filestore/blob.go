package filestore

import (
	"context"
	"errors"
	"fmt"

	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/storage"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Lock the blob before reading references. All reference changes use this order.
func (s *Store) withBlob(ctx context.Context, column, value string, fn func(*Store, *blobEntity) error) error {
	if value == "" {
		return ErrInvalidArgument
	}
	return s.blobDAO.DB(ctx).Transaction(func(tx *gorm.DB) error {
		scoped := *s
		scoped.blobDAO = s.blobDAO.WithTx(tx)
		scoped.fileDAO = s.fileDAO.WithTx(tx)
		var blob blobEntity
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where(clause.Eq{Column: clause.Column{Name: column}, Value: value}).Take(&blob).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fn(&scoped, nil)
		}
		if err != nil {
			return err
		}
		return fn(&scoped, &blob)
	})
}

func (s *Store) latestCompleted(ctx context.Context, blobID string) (*fileEntity, error) {
	return s.fileDAO.GetByCond(ctx, &fileCond{BaseCond: gormdao.BaseCond{OrderField: "created_at DESC, id DESC"}, BlobID: blobID, Status: FileStatusCompleted})
}

// FindByHash returns the latest completed file, never a pending blob.
func (s *Store) FindByHash(ctx context.Context, hash string) (*File, bool, error) {
	if hash == "" {
		return nil, false, ErrInvalidArgument
	}
	blob, err := s.blobDAO.GetByCond(ctx, &blobCond{ContentHash: hash})
	if err != nil || blob == nil {
		return nil, false, err
	}
	rec, err := s.latestCompleted(ctx, blob.ID)
	if err != nil || rec == nil {
		return nil, false, err
	}
	return fileFromBlob(rec, blob), true, nil
}

func (s *Store) ExistsByHash(ctx context.Context, hash string) (bool, error) {
	_, ok, err := s.FindByHash(ctx, hash)
	return ok, err
}

// UploadByHash creates an independent file. Callers must authorize reuse first.
func (s *Store) UploadByHash(ctx context.Context, req UploadByHashRequest) (*File, bool, error) {
	if req.Size < 0 {
		return nil, false, ErrInvalidArgument
	}
	f, err := s.attach(ctx, req, "", attachExisting)
	if errors.Is(err, ErrUploadInProgress) {
		return nil, false, nil
	}
	return f, f != nil && err == nil, err
}

type attachMode uint8

const (
	attachExisting attachMode = iota // no new object
	attachUploaded                   // Store owns the newly written object
	attachRecorded                   // caller owns the candidate object
	attachMultipart
)

// An empty key only attempts reuse. A multipart request reserves a fresh blob.
func (s *Store) attach(ctx context.Context, req UploadByHashRequest, key string, mode attachMode) (*File, error) {
	var file *File
	var obsolete string
	var insertFailed bool
	var session string
	write := func(t *Store, b *blobEntity) error {
		if b != nil {
			rec, err := t.latestCompleted(ctx, b.ID)
			if err != nil {
				return err
			}
			if rec != nil {
				if mode == attachMultipart {
					return ErrContentExists
				}
				if req.Size > 0 && req.Size != b.Size {
					return ErrSizeMismatch
				}
			} else {
				var active int64
				if err := t.fileDAO.DB(ctx).Model(&fileEntity{}).Where("blob_id = ? AND status IN ?", b.ID, []FileStatus{FileStatusUploading, FileStatusMerging}).Count(&active).Error; err != nil {
					return err
				}
				if active > 0 {
					return ErrUploadInProgress
				}
				if key == "" {
					return nil
				}
				if err := t.fileDAO.DB(ctx).Model(&fileEntity{}).Where("blob_id = ?", b.ID).Updates(map[string]any{"blob_id": "", "multipart_upload_id": ""}).Error; err != nil {
					return err
				}
				if err := t.blobDAO.Delete(ctx, b.ID, ""); err != nil {
					return err
				}
				obsolete = b.StorageURI
				b = nil
			}
		}
		if b == nil {
			if key == "" {
				return nil
			}
			b = &blobEntity{ContentHash: req.ContentHash, Size: req.Size, StorageURI: t.buildStorageURI(key)}
			if err := t.blobDAO.Insert(ctx, b); err != nil {
				insertFailed = true
				return err
			}
		}
		rec := &fileEntity{BlobID: b.ID, Name: req.Name, MimeType: req.MimeType, Scene: req.Scene, Status: FileStatusCompleted}
		if mode == attachMultipart {
			var err error
			session, err = t.st.CreateMultipart(ctx, t.bucket, key, storage.CreateMultipartInput{ContentType: req.MimeType, Size: req.Size})
			if err != nil {
				return fmt.Errorf("filestore.CreateMultipartUpload: create multipart upload: %w", err)
			}
			rec.MultipartUploadID = session
			rec.Status = FileStatusUploading
		}
		if err := t.fileDAO.Insert(ctx, rec); err != nil {
			return err
		}
		file = fileFromBlob(rec, b)
		return nil
	}
	err := s.withBlob(ctx, "content_hash", req.ContentHash, write)
	if err != nil && insertFailed {
		// A concurrent writer can win the unique key. Re-read in a fresh transaction.
		obsolete = ""
		err = s.withBlob(ctx, "content_hash", req.ContentHash, write)
	}
	if err != nil {
		// A failed commit has an unknown outcome. Only clean up on confirmed rollback.
		if file == nil && key != "" && mode == attachUploaded {
			_ = s.st.DeleteObject(ctx, s.bucket, key)
		}
		if session != "" && file == nil {
			_ = s.st.AbortMultipart(ctx, storage.MultipartRef{Bucket: s.bucket, Key: key, UploadID: session})
		}
		return nil, err
	}
	if obsolete != "" && file != nil && obsolete != file.StorageURI {
		_ = s.removeObject(ctx, obsolete)
	}
	return file, nil
}

func (s *Store) removeObject(ctx context.Context, uri string) error {
	_, bucket, key, err := s.parseStorageURI(uri)
	if err != nil {
		return err
	}
	if err = s.st.DeleteObject(ctx, bucket, key); errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	return err
}

// Delete 软删除文件，最后一个引用消失后再回收存储对象。
func (s *Store) Delete(ctx context.Context, id string) error {
	rec, err := s.fileDAO.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if rec == nil {
		return ErrFileNotFound
	}
	if rec.BlobID == "" {
		return s.fileDAO.Delete(ctx, id, "")
	}
	var obsolete string
	err = s.withBlob(ctx, "id", rec.BlobID, func(t *Store, b *blobEntity) error {
		current, err := t.fileDAO.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if current == nil {
			return ErrFileNotFound
		}
		if err = t.fileDAO.Delete(ctx, id, ""); err != nil {
			return err
		}
		if b == nil {
			return nil
		}
		n, err := t.fileDAO.CountByCond(ctx, &fileCond{BlobID: b.ID})
		if err != nil || n > 0 {
			return err
		}
		obsolete = b.StorageURI
		return t.blobDAO.Delete(ctx, b.ID, "")
	})
	if err != nil || obsolete == "" {
		return err
	}
	return s.removeObject(ctx, obsolete)
}
