# filestore 迁移材料

## 目录

| 文件 | 用途 |
|---|---|
| `mysql.sql` / `postgres.sql` | **旧版命名迁移**（`core_file` -> `core_file_blob` 等），保留不动，仅适用于旧命名迁移 |
| `global_dedup/mysql.sql` / `global_dedup/postgres.sql` | **本次全局去重三表**的 staging 建表 + 切换 + 回退 SQL |
| `backfill/` | 离线回填 Go 工具（只读预检 Precheck、写 staging Apply、对账 Verify） |

## 1. 只读预检（Precheck）

`backfill.Precheck(ctx, db, reader, opts)` 只读，不写任何表。逐对象**回读**（不靠 SQL）计算
实际 SHA-256 / 大小 / MIME，按实际哈希分组，产出：

- `Report.ScannedFiles` / `CompletedFiles` / `SoftDeleted` / `InFlight`；
- `Report.Blobs`：新 Blob 计划（最早创建可读对象为主记录，同时间按 ID 排序）；
- `Report.Files` / `Report.BlobMapping`：旧 BlobID -> 新 BlobID 的映射；
- `Report.Anomalies`：`unreadable` / `invalid_uri` / `missing_blob` / `unreferenced_blob` /
  `in_flight` / `size_mismatch` / `hash_mismatch`。**异常不得静默丢弃**。

`Report.HasBlocking()` 为 true（存在 `unreadable` / `invalid_uri` / `missing_blob` /
`hash_mismatch`）时**阻止切换**，必须先解决并重新预检。

> 旧实现接受非标准指纹（`content_hash` 不一定是 SHA-256），因此**不能**按旧哈希合并；
> 必须按回读得到的实际 SHA-256 分组。

## 2. 建 staging 表 + 回填

```sh
# 1) 停写并备份（应用先停写，等待在途操作结束）
# 2) 执行 global_dedup/mysql.sql（或 postgres.sql）的「建 staging 三表」段
#    —— 表名 core_file_blob_new / core_file_new / core_file_upload_new，索引带 _new 后缀，
#       避免与旧 core_file / core_file_blob 同名表与索引冲突。
# 3) 运行回填：Precheck -> Apply
```

`backfill.Apply(ctx, db, report, opts)` 把计划写入 staging 表：
- 保留 File 原 `id` / `app_id` / `name` / `scene` / 时间戳 / 软删除状态；
- 幂等：按主键 OnConflict DoNothing，可重复执行、断点续跑；
- 历史在途（`status != completed`）任务在停写前完成或终止，切换后按需重新发起；
- 旧物理对象保持原样（不删除）。

## 3. 差异报告（Verify）

`backfill.Verify(ctx, db, report, opts)` 对账：staging Blob/File 数量、FileID 集合
（以 Report.Files 为准）、content_hash 唯一性（无重复分组）。`OK==false` 时不允许切换。

人工复核项（报告模板）：

| 项 | 期望 | 结果 |
|---|---|---|
| 各应用已完成 File 数量 | 与旧库一致 | 由 Verify 报告打印 |
| 各应用已软删除数量 | 与旧库一致 | 由 Precheck/Verify 报告打印 |
| 哈希唯一性（content_hash） | 无重复 | Verify.Problems 为空 |
| 零悬空引用（File.blob_id） | 0 | Report.Anomalies 无 missing_blob |
| 对象可读 + SHA-256/大小/MIME | 全部通过 | HasBlocking()==false |

## 4. 切换与回退命令

- 切换 SQL 见 `global_dedup/*.sql` 的「切换」段：旧表 -> `*_legacy`，staging -> 正式名，
  并修正索引名（`*_new` -> 原名）。
- 回退 SQL 见「回退」段：旧表还原；若切换后已有增量写入，先停写保存增量再制定方案，
  **禁止直接覆盖**。
- 切换前打开开关须核对上述 Verify 报告；开放写入前抽测各应用历史下载、越权拒绝、软删除可见性。

## 5. 演练（自动/手工）

`backfill` 单测在 SQLite 上覆盖：Precheck 分组与异常、软删除保留、Apply 幂等、Verify。
真库演练（MySQL 8 / PostgreSQL 18，docker 可用）需按本手册在隔离副本重复执行
「预检 -> 建 staging -> 回填 -> 对账 -> 切换 -> 回退」，并记录「中断恢复 / 重复执行」结果。
**未在真库演练前不得当作通过。**
