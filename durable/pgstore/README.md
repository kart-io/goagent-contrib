# 租约事务与提交不确定清理

租约的进程内逻辑（闸门、令牌、续约、补偿、关闭）在 GoAgent 的 `core/durable/leasestore`，本包是它的 PostgreSQL 后端（`backend.go`），下文说明后端各方法的事务与锁。

`AcquireLease` 与 `ReleaseLease` 在同一 `(ns, id)` 上使用事务级 advisory 排他锁，直到提交或回滚才释放。获取租约的 COMMIT 响应丢失时，清理等待该事务结束，再按完整 `(ns, id, token)` 删除，保留其他持有者的 token。

获取、清理、Save/SaveAll、RemoveScope、PruneRemoved 和 SessionStore 写事务均显式使用 READ COMMITTED，不依赖连接默认隔离级别。清理的 DELETE 和 scope 墓碑检查必须是获锁后的独立语句，不能与加锁合并到同一 SQL/CTE：PostgreSQL 的语句快照在等待前建立。仅拆成两条 SQL 也不足以支持 REPEATABLE READ 的事务快照。依据：[事务隔离](https://www.postgresql.org/docs/current/transaction-iso.html)、[advisory 锁](https://www.postgresql.org/docs/current/explicit-locking.html#ADVISORY-LOCKS)。

RemoveScope 与 PruneRemoved 获锁后重新判定墓碑，重复操作不会因连接默认 RR 使用旧快照而报序列化错误。SessionStore 的追加、批量比较与 Fork 同样依赖获行锁后的已提交状态：追加冲突返回 `ErrSessionConflict`，Fork 复制完整前缀，`Delete`（`session.Deleter`）先锁会话行再删事件与会话行、会话不存在时同样成功；token 条件和事务行锁仍保护快照写入。这些操作覆盖整个写事务的隔离级别，不修改连接或服务器的默认配置。

获取顺序为 scope 共享锁 → lease 排他锁 → 行锁；清理只取 lease 锁与行锁，不请求 scope 锁，也不因 scope 墓碑跳过清理。lease 使用双 int 键，scope 使用单 bigint 键，两种锁空间互不重叠；哈希碰撞仅增加串行等待，不改变实际行匹配。

`OpTimeout` 未设置时为 3 秒；用于锁与续约时不超过 `(LeaseTTL-2*RenewInterval)/2`，写事务时限保持 3 秒。显式设置的值须满足 `OpTimeout < LeaseTTL-2*RenewInterval` 且 `2*OpTimeout < LeaseTTL-RenewInterval`，否则 `New` 报错。

清理仍受 `OpTimeout` 限制。数据库不可用、等待超时或清理自身提交结果不确定时，通过 `OnError("delete_lease", err)` 报告，残留租约由 TTL 兜底；这不是无限等待或保证清理必达的协议。串行化要求并发获取者也使用相同租约锁，混用旧实现时不具备该保证。

Lock 的获取尝试同时受调用方 context 和 `OpTimeout` 限制，连接池、scope/lease advisory 等待可以被取消。尚未尝试 INSERT 的失败无需清理；一旦尝试写入，任何错误都以 `leasestore.Uncertain` 返回，引擎随即触发独立 `OpTimeout` 的按 token 补偿，调用方取消不会取消补偿。COMMIT 已成功而调用方在登记持有者前取消时，也先清理自身 token 再释放 gate，不登记 owners。取消返回的错误同时包装 `ErrLockUnavailable` 和调用方的 `context.Canceled` / `context.DeadlineExceeded`。因此发生写入不确定性时，返回可能晚于调用方期限，最长还要等待一次补偿期限；成功登记之后的取消仍由调用方负责 unlock。

回归测试使用隔离 schema 与真实事务，观察 `pg_locks` / `pg_blocking_pids` 确认清理在获取事务结束前阻塞，并验证提交、回滚、其他 token、默认 REPEATABLE READ、获取端锁协议及 scope 锁顺序。`TestAcquireUncertainCommitCleanup` 继续覆盖 COMMIT 发出后断开连接的故障。上述测试不重启数据库、不改全局同步复制配置。

`TestLockCancellationDuringAdvisoryWait` 覆盖公开 Lock 的真实 scope/lease 等待、取消及截止时间，确认在阻塞事务释放前返回并且没有残留租约（进程内的闸门与持有者登记由 leasestore 自己的测试覆盖）。`TestLockCancelledAfterCommit` 覆盖收到提交成功和丢失提交响应后的取消及独立补偿。`TestSaveRejectsTombstoneAfterScopeWait`、`TestScopeMaintenanceAfterConcurrentTransaction`、`TestSessionWritesAfterRowWait` 用 RC/RR 默认值对照，验证等锁期间提交后的墓碑拒写、重复删除/回收及会话行锁语义。

# 快照列的压缩方式（可选调优）

`goagent_durable_snapshot.data` 默认用 PostgreSQL 的 pglz 做 TOAST 压缩。写入已经压缩过的大快照（例如长期记忆的基础快照）时，pglz 的 CPU 开销大、收益小。`SnapshotCompressionLZ4` 把该列改为 lz4：同表中可压缩的 JSON 快照仍然压缩，大快照写入明显更快（长期记忆 5k 条记录时的 Save 实测：pglz 73～109ms，lz4 34～39ms）。

- 前提：PostgreSQL 14+，服务端支持 lz4。不满足时语句报错，表不变。
- 影响：只改元数据，不重写表。已有的值保持原压缩方式，直到被改写。新旧二进制都能读写，因此不升级 `SchemaVersion`。
- 执行：由宿主纳入迁移流程，执行前设置 `lock_timeout`，避免排在长事务之后阻塞业务。
- 回滚：执行 `SnapshotCompressionPGLZ`，同样只影响之后写入的值。
- 验证：`TestSnapshotCompressionTuning` 覆盖迁移前、迁移后、回滚后三种值的读写。

`ReadEventPage(ctx, pool, id, after, limit, EventFilter)` 是只读的分页读取：按 seq 升序返回 seq > after 的事件原文，类型筛选（指定类型、排除类型、排除前缀）和 limit 都在数据库侧完成，不经过租约。需要在数据库侧筛选会话事件的模块（例如 `management/pgstore` 的业务历史）调用它，不自己写本包的表名。
