-- Run once with writers stopped and a verified backup.
BEGIN;
ALTER TABLE core_file RENAME TO core_file_blob;
ALTER TABLE core_file_upload RENAME TO core_file;
ALTER TABLE core_file RENAME COLUMN file_id TO blob_id;
ALTER TABLE core_file RENAME COLUMN upload_id TO multipart_upload_id;
ALTER INDEX uk_app_app_hash RENAME TO uk_app_content_hash;
ALTER INDEX idx_core_file_upload_deleted_at RENAME TO idx_core_file_deleted_at;
ALTER INDEX idx_core_file_upload_file_id RENAME TO idx_core_file_blob_id;
ALTER INDEX idx_core_file_upload_upload_id RENAME TO idx_core_file_multipart_upload_id;
ALTER INDEX idx_core_file_upload_status RENAME TO idx_core_file_status;
ALTER INDEX idx_core_file_upload_scene RENAME TO idx_core_file_scene;
COMMIT;
