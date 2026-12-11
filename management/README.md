# GoAgent 管理扩展与验收宿主

通用管理服务已迁入 `github.com/kart-io/goagent/management`，原生/Graph 适配和 HTTP Handler 也使用核心新入口。这里不再提供旧根包或兼容转发。

| 保留目录 | 职责 |
| --- | --- |
| `pgstore` | management.Store、HistoryReader 与 ReconciliationStore 的 PostgreSQL 实现，只包含 SQL：游标格式、业务历史的可见规则、核对记录的判等规则都来自核心的 `management` 包，三个端口各由 `management/storetest` 的一致性测试约束。表结构以常量 `Schema` 公布（含 `mg_reconciliations`，可重复执行），由宿主纳入自己的迁移；`Migrate` 只是执行 `Schema` 的便捷函数，供测试和示例使用；会话事件通过 `durable/pgstore.ReadEventPage` 读取，本包不写它的表名；`History` 按存储内容原样返回事件（含 `Surface`）；`List`/`History` 的 limit 为 0 表示不限 |
| `integration` | 真实数据库、HTTP、审批、进程恢复与并发集成测试 |
| `examples/host` | 离线退款 Agent 的可运行宿主，默认8组、扩展20组HTTP黑盒案例 |
| `harness` | 可选独立模块，对接 background 和 effects |

- [核心管理说明](https://github.com/kart-io/goagent/blob/master/management/README.md)
- [核心迁移指南](https://github.com/kart-io/goagent/blob/master/docs/guides/MANAGEMENT_MIGRATION.md)
- [当前 OpenAPI](https://github.com/kart-io/goagent/blob/master/management/httpapi/openapi.yaml)
- [扩展案例验收报告](https://github.com/kart-io/goagent/blob/master/docs/evaluation/2026-11-08-management-expanded-cases/REPORT.md)
- [真实模型案例与复跑命令](docs/live-model.md)
- [迁移验收结果](docs/core-migration.md)、[运行与恢复](docs/operations.md)、[验收案例](docs/acceptance.md)
- docs 中原规划、案例日志和合并记录保留为迁移前的历史证据，不代表当前包归属。

## 联合开发与验证

必须使用包含新 management 包的 GoAgent 源码；v0.50.0 没有该包。本模块锁定核心修复提交 `6747dc0b0d73` 对应的 Go 伪版本，该提交已推送至核心仓库 master。远端 CI 同样锁定该核心提交。跨仓交付须先推送核心、再推送 contrib；联合开发验证显式使用临时 workspace，不在核心提交本机路径或旧接口回退。

```bash
# 在 contrib 根目录运行；先准备专用 Postgres 17.6 并等待就绪。
export GOAGENT_CORE_ROOT=/path/to/goagent
export GOAGENT_PGSTORE_DSN='postgres://postgres:management-local@127.0.0.1:55441/postgres?sslmode=disable'
bash scripts/with-local-modules.sh go -C management test -race -count=1 -timeout 240s ./...
bash scripts/with-local-modules.sh go -C management run ./examples/host -migrate -verify -listen 127.0.0.1:0
```

`-migrate` 显式初始化管理表、执行日志表和案例退款表；构造器不隐式建表。案例断言批准退款只执行一次、重复提交复用 Task、Token 为 10、旧 Session/Fork 绑定 v1、新 Session 绑定 v2。8 组黑盒案例由 examples/host/test_cases.py 驱动真实 TCP HTTP 并查询数据库核对。

宿主认证通过 Authorization Bearer local-demo；生产接入必须替换可信身份和 Authorizer。所有创建/命令使用 Idempotency-Key，修订更新使用 expected_revision。领域错误使用核心 `management.ErrManagement*`；JSON 类型与编解码采用核心 `codec/json`。

未设置 DSN 的测试跳过不构成持久验收；数据库重启和同步提交故障测试只允许在指定专用容器执行。原 pgstore 相对开发绑定仍保留在扩展模块，不进入核心依赖图。

## 扩展功能案例

在原8组退款HTTP基线上，`--extended` 增加12组功能与边界案例，共20组。覆盖注册幂等、配置不可覆盖与大整数、发布失败/CAS、显式旧版本、列表游标、非法输入、同会话排队取消、终态保护、历史分页、精确轮次Fork和停用Fork。支持在同一专用数据库重复运行，跨Agent汇总按本轮增量核对。

```bash
export GOAGENT_CASE_DIR="$PWD/.claude/management-expanded"
mkdir -p "$GOAGENT_CASE_DIR"
bash scripts/with-local-modules.sh go -C management build -o "$GOAGENT_CASE_DIR/host" ./examples/host
python3 management/examples/host/test_cases.py --extended --host-binary "$GOAGENT_CASE_DIR/host" --postgres-container "$GOAGENT_CASE_CONTAINER" --output "$GOAGENT_CASE_DIR/http.json"
bash scripts/with-local-modules.sh go -C management test -race -count=1 -run '^TestExpanded' ./integration
```

运行前沿用上文设置GOAGENT_CORE_ROOT、GOAGENT_PGSTORE_DSN；GOAGENT_CASE_CONTAINER必须指向同一个专用Postgres。四项新增数据库业务案例验证：停用Fork及启用后重试、跨租户同幂等键隔离、容量拒绝在取消释放后重新接纳、普通输入等待在重建宿主后续跑（含无效输入拒绝和SQL效果一次）。

数据库重启回归（设置GOAGENT_PGSTORE_CONTAINER）必须使用固定主机端口；Docker自动分配的端口可能在重启后变化，原DSN将失效。HTTP案例可使用独立容器，避免被数据库故障注入中断。
