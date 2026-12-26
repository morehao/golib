-- Run once with writers stopped and a verified backup.
RENAME TABLE core_file TO core_file_blob, core_file_upload TO core_file;
ALTER TABLE core_file RENAME COLUMN file_id TO blob_id;
ALTER TABLE core_file RENAME COLUMN upload_id TO multipart_upload_id;
ALTER TABLE core_file_blob RENAME INDEX uk_app_app_hash TO uk_app_content_hash;
ALTER TABLE core_file RENAME INDEX idx_core_file_upload_deleted_at TO idx_core_file_deleted_at;
ALTER TABLE core_file RENAME INDEX idx_core_file_upload_file_id TO idx_core_file_blob_id;
ALTER TABLE core_file RENAME INDEX idx_core_file_upload_upload_id TO idx_core_file_multipart_upload_id;
ALTER TABLE core_file RENAME INDEX idx_core_file_upload_status TO idx_core_file_status;
ALTER TABLE core_file RENAME INDEX idx_core_file_upload_scene TO idx_core_file_scene;
