package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"log/slog"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/lib/pq"
	"github.com/mattn/go-sqlite3"

	"github.com/kart-io/goagent/codec/json"
	agentcore "github.com/kart-io/goagent/core"
	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/kart-io/goagent/interfaces"
)

// unionKeyword 匹配作为独立单词的 UNION，不论两侧是空白、括号还是紧跟在数字之后（1UNION）。
var unionKeyword = regexp.MustCompile(`(?i)(?:^|[^a-z_])union(?:[^a-z0-9_]|$)`)

// alwaysTrueCondition 匹配 OR/AND 后面的 1=1、'1'='1'、TRUE 等恒真条件，允许其间有任意空白和左括号。
// 1 和 TRUE 之前必须有分隔，否则 or1=1 这样的列名会被误拦。
var alwaysTrueCondition = regexp.MustCompile(
	`(?i)(?:^|[^a-z_])(?:or|and)(?:[\s\v(]+(?:1[\s\v]*=[\s\v]*1|true\b)` +
		`|[\s\v(]*(?:'1'[\s\v]*=[\s\v]*'1'|"1"[\s\v]*=[\s\v]*"1"|` + "`1`[\\s\\v]*=[\\s\\v]*`1`" + `))`)

// sanitizeQuery performs SQL query sanitization checks.
//
// WARNING: This is NOT a complete SQL injection prevention solution.
// ALWAYS use parameterized queries for user inputs.
//
// This function provides defense-in-depth by catching obvious injection attempts,
// but it should never be the only defense mechanism. It performs the following checks:
// - Multiple statements (prevents statement chaining)
// - Comment injection (prevents comment-based bypasses)
// - UNION-based injection (prevents data exfiltration)
// - Boolean expression injection (prevents authentication bypasses)
//
// IMPORTANT: This sanitization cannot protect against:
// - Injection in table/column names (these cannot be parameterized)
// - Complex injection patterns specific to certain SQL dialects
// - Second-order injection attacks
//
// ALWAYS implement proper application-level validation for:
// - Table and column name whitelisting
// - Input validation and type checking
// - Least-privilege database access controls
// - Query logging and monitoring
func sanitizeQuery(query string) error {
	query = strings.TrimSpace(query)

	// Check for multiple statements (basic check)
	if strings.Contains(strings.TrimRight(query, "; \t\r\n"), ";") {
		return agentErrors.New(agentErrors.KindInvalidInput, "multiple SQL statements not allowed")
	}

	// Check for comment injection attempts
	if strings.Contains(query, "--") || strings.Contains(query, "/*") {
		return agentErrors.New(agentErrors.KindInvalidInput, "SQL comments not allowed for security")
	}

	// Check for UNION-based injection
	if unionKeyword.MatchString(query) {
		return agentErrors.New(agentErrors.KindInvalidInput, "UNION statements not allowed for security")
	}

	// Check for obvious boolean-based injection patterns
	if alwaysTrueCondition.MatchString(query) {
		return agentErrors.New(agentErrors.KindInvalidInput, "suspicious boolean expression detected")
	}

	return nil
}

// DatabaseQueryTool executes SQL queries against various databases
// SECURITY NOTES:
// - Always use parameterized queries with the 'params' field
// - Table and column names cannot be parameterized - validate them separately
// - Consider implementing query templates or whitelists for production use
// - Enable query logging and monitoring for suspicious patterns
type DatabaseQueryTool struct {
	mu          sync.Mutex         // 保护 connections；持锁时不做网络操作
	connections map[string]*sql.DB // 按 connection_id 保留的连接
	maxRows     int
	timeout     time.Duration
}

// NewDatabaseQueryTool creates a new database query tool
func NewDatabaseQueryTool() *DatabaseQueryTool {
	return &DatabaseQueryTool{
		connections: make(map[string]*sql.DB),
		maxRows:     1000,
		timeout:     30 * time.Second,
	}
}

// Name returns the tool name
func (t *DatabaseQueryTool) Name() string {
	return "database_query"
}

// Description returns the tool description
func (t *DatabaseQueryTool) Description() string {
	return "Executes SQL queries against databases with support for MySQL, PostgreSQL, and SQLite"
}

// ArgsSchema returns the arguments schema as a JSON string
func (t *DatabaseQueryTool) ArgsSchema() string {
	schema := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"connection": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"driver": map[string]interface{}{
						"type":        "string",
						"enum":        []string{"mysql", "postgres", "sqlite"},
						"description": "Database driver",
					},
					"dsn": map[string]interface{}{
						"type":        "string",
						"description": "Data source name (connection string)",
					},
					"connection_id": map[string]interface{}{
						"type":        "string",
						"description": "Reusable connection identifier",
					},
				},
				"required": []string{"driver"},
			},
			"query": map[string]interface{}{
				"type":        "string",
				"description": "SQL query to execute",
			},
			"params": map[string]interface{}{
				"type":        "array",
				"items":       map[string]interface{}{"type": []interface{}{"string", "number", "boolean", "null"}},
				"description": "Query parameters for prepared statements",
			},
			"operation": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"query", "execute", "transaction"},
				"default":     "query",
				"description": "Operation type",
			},
			"transaction": map[string]interface{}{
				"type": "array",
				"items": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"query":  map[string]interface{}{"type": "string"},
						"params": map[string]interface{}{"type": "array"},
					},
				},
				"description": "Multiple queries to execute in a transaction",
			},
			"max_rows": map[string]interface{}{
				"type":        "integer",
				"default":     t.maxRows,
				"description": "Maximum rows to return",
			},
			"timeout": map[string]interface{}{
				"type":        "integer",
				"default":     30,
				"description": "Query timeout in seconds",
			},
		},
		"required": []string{"connection"},
	}

	schemaJSON, _ := json.Marshal(schema)
	return string(schemaJSON)
}

// OutputSchema returns the output schema

// Execute runs the database query
func (t *DatabaseQueryTool) Execute(ctx context.Context, input *interfaces.ToolInput) (*interfaces.ToolOutput, error) {
	params, err := t.parseDBInput(input.Args)
	if err != nil {
		return nil, agentErrors.Newf(agentErrors.KindInvalidInput, "invalid input: %v", err)
	}

	// Get or create connection
	db, err := t.getConnection(params.Connection)
	if err != nil {
		return nil, agentErrors.Wrapf(err, agentErrors.KindOf(err), "connection error (driver %q, connection_id %q)", params.Connection.Driver, params.Connection.ConnectionID)
	}
	if params.Connection.ConnectionID == "" {
		// 没有标识的连接不会再被用到
		defer closeConnection(db, params.Connection)
	}

	// Create context with timeout
	queryCtx, cancel := context.WithTimeout(ctx, time.Duration(params.Timeout)*time.Second)
	defer cancel()

	startTime := time.Now()

	// Execute based on operation type
	var result interface{}
	switch params.Operation {
	case "query":
		result, err = t.executeQuery(queryCtx, db, params)
	case "execute":
		result, err = t.executeStatement(queryCtx, db, params)
	case "transaction":
		result, err = t.executeTransaction(queryCtx, db, params)
	default:
		return nil, agentErrors.Newf(agentErrors.KindInvalidInput, "unsupported operation %q", params.Operation)
	}

	executionTime := time.Since(startTime).Milliseconds()

	if err != nil {
		return &interfaces.ToolOutput{
			Result: map[string]interface{}{
				"error":             err.Error(),
				"execution_time_ms": executionTime,
			},
			Error: err.Error(),
		}, err
	}

	// Add execution time to result
	if resultMap, ok := result.(map[string]interface{}); ok {
		resultMap["execution_time_ms"] = executionTime
	}

	return &interfaces.ToolOutput{
		Result:  result,
		Success: true,
	}, nil
}

// Implement Runnable interface
func (t *DatabaseQueryTool) Invoke(ctx context.Context, input *interfaces.ToolInput) (*interfaces.ToolOutput, error) {
	return t.Execute(ctx, input)
}

func (t *DatabaseQueryTool) Stream(ctx context.Context, input *interfaces.ToolInput) (<-chan agentcore.StreamChunk[*interfaces.ToolOutput], error) {
	ch := make(chan agentcore.StreamChunk[*interfaces.ToolOutput])
	go func() {
		defer close(ch)
		output, err := t.Execute(ctx, input)
		if err != nil {
			ch <- agentcore.StreamChunk[*interfaces.ToolOutput]{Error: err}
		} else {
			ch <- agentcore.StreamChunk[*interfaces.ToolOutput]{Data: output}
		}
	}()
	return ch, nil
}

// maxOpenConns 是每个连接池的连接数上限。
const maxOpenConns = 10

func closeConnection(db *sql.DB, config connectionConfig) {
	if err := db.Close(); err != nil {
		slog.Error("failed to close database connection",
			"error", err,
			"connection_id", config.ConnectionID,
			"driver", config.Driver,
			"component", "database_query_tool")
	}
}

// getConnection gets or creates a database connection.
// 未指定 connection_id 时，返回的连接由调用方关闭。
func (t *DatabaseQueryTool) getConnection(config connectionConfig) (*sql.DB, error) {
	// Check for existing connection
	if config.ConnectionID != "" {
		t.mu.Lock()
		db, exists := t.connections[config.ConnectionID]
		t.mu.Unlock()
		if exists {
			// Verify connection is still alive
			// NOTE: Using background context with timeout for connection health check
			// as this is a maintenance operation independent of request context
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			// 连接全被占用时 Ping 等不到连接，不代表连接已失效，关闭会让排队的查询失败
			if err := db.PingContext(ctx); err == nil || db.Stats().InUse >= maxOpenConns {
				return db, nil
			}
			// Connection is dead, remove it；其他调用可能已换上新连接，只移除失效的这个
			t.mu.Lock()
			if t.connections[config.ConnectionID] == db {
				delete(t.connections, config.ConnectionID)
			}
			t.mu.Unlock()
			closeConnection(db, config)
		}
	}

	// Create new connection
	driver := config.Driver
	// The public schema uses sqlite; mattn/go-sqlite3 registers sqlite3.
	// Keep accepting sqlite3 for existing callers as well.
	if driver == "sqlite" {
		driver = "sqlite3"
	}
	db, err := sql.Open(driver, config.DSN)
	if err != nil {
		// sql.Open 只校验驱动是否注册，驱动名来自工具参数。
		return nil, agentErrors.Wrap(err, agentErrors.KindInvalidInput, "open database")
	}

	// Configure connection pool
	db.SetMaxOpenConns(maxOpenConns)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(5 * time.Minute)

	// Test connection
	// NOTE: Using background context with timeout for initial connection test
	// as this is a setup operation independent of request context
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		closeConnection(db, config)
		return nil, agentErrors.Wrap(err, pingErrorKind(err), "ping database")
	}

	// Store connection if ID provided
	if config.ConnectionID != "" {
		t.mu.Lock()
		existing, exists := t.connections[config.ConnectionID]
		if !exists {
			t.connections[config.ConnectionID] = db
		}
		t.mu.Unlock()
		if exists {
			// 并发的调用已先建好，沿用它的
			closeConnection(db, config)
			return existing, nil
		}
	}

	return db, nil
}

// 服务端暂时不可用、稍后重试可能成功的 Ping 错误。
var (
	retryablePingErrors = []error{context.DeadlineExceeded, driver.ErrBadConn, io.EOF, io.ErrUnexpectedEOF, mysql.ErrInvalidConn}
	// 1040：连接数已满；1053：服务端关闭中；1203：该用户连接数已满。
	retryableMySQLErrors = map[uint16]bool{1040: true, 1053: true, 1203: true}
	// 53：资源不足（含连接数已满）；57：管理员干预（含启动中、关闭中）。
	retryablePQClasses    = map[pq.ErrorClass]bool{"53": true, "57": true}
	retryableSQLiteErrors = map[sqlite3.ErrNo]bool{sqlite3.ErrBusy: true, sqlite3.ErrLocked: true}
)

// pingErrorKind 区分 Ping 失败的原因：服务端暂时不可用可重试；其余（凭据、DSN、主机名拼错、库不存在等）来自工具参数，重试无用。
func pingErrorKind(err error) agentErrors.Kind {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		return agentErrors.KindInvalidInput
	}
	if isRetryablePingError(err) {
		return agentErrors.KindUnavailable
	}
	return agentErrors.KindInvalidInput
}

func isRetryablePingError(err error) bool {
	for _, target := range retryablePingErrors {
		if errors.Is(err, target) {
			return true
		}
	}
	var (
		netErr   net.Error
		mysqlErr *mysql.MySQLError
		pqErr    *pq.Error
		liteErr  sqlite3.Error
	)
	switch {
	case errors.As(err, &netErr):
		return true
	case errors.As(err, &mysqlErr):
		return retryableMySQLErrors[mysqlErr.Number]
	case errors.As(err, &pqErr):
		return retryablePQClasses[pqErr.Code.Class()]
	case errors.As(err, &liteErr):
		return retryableSQLiteErrors[liteErr.Code]
	}
	return false
}

// executeQuery executes a SELECT query
func (t *DatabaseQueryTool) executeQuery(ctx context.Context, db *sql.DB, params *dbParams) (interface{}, error) {
	// Validate query is SELECT
	query := strings.TrimSpace(params.Query)
	if !strings.HasPrefix(strings.ToUpper(query), "SELECT") &&
		!strings.HasPrefix(strings.ToUpper(query), "SHOW") &&
		!strings.HasPrefix(strings.ToUpper(query), "DESCRIBE") {
		return nil, agentErrors.New(agentErrors.KindInvalidInput, "query operation only supports SELECT/SHOW/DESCRIBE statements")
	}

	// Perform security sanitization
	if err := sanitizeQuery(query); err != nil {
		return nil, err
	}

	// Execute query
	rows, err := db.QueryContext(ctx, query, params.Params...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			slog.Error("failed to close rows",
				"error", closeErr,
				"component", "database_query_tool",
				"operation", "executeQuery",
				"query", query)
		}
	}()

	// Get column names
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}

	// Prepare result
	result := map[string]interface{}{
		"columns": columns,
		"rows":    make([][]interface{}, 0),
	}

	// Scan rows
	rowCount := 0
	for rows.Next() && rowCount < params.MaxRows {
		// Create slice for row values
		values := make([]interface{}, len(columns))
		valuePtrs := make([]interface{}, len(columns))
		for i := range values {
			valuePtrs[i] = &values[i]
		}

		// Scan row
		if err := rows.Scan(valuePtrs...); err != nil {
			return nil, err
		}

		// Convert values to proper types
		rowData := make([]interface{}, len(columns))
		for i, val := range values {
			rowData[i] = t.convertValue(val)
		}

		result["rows"] = append(result["rows"].([][]interface{}), rowData)
		rowCount++
	}

	// Check for errors during iteration
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return result, nil
}

// executeStatement executes INSERT/UPDATE/DELETE statements
func (t *DatabaseQueryTool) executeStatement(ctx context.Context, db *sql.DB, params *dbParams) (interface{}, error) {
	// Validate query is not SELECT
	query := strings.TrimSpace(params.Query)
	if strings.HasPrefix(strings.ToUpper(query), "SELECT") {
		return nil, agentErrors.New(agentErrors.KindInvalidInput, "execute operation does not support SELECT statements")
	}

	// Perform security sanitization
	if err := sanitizeQuery(query); err != nil {
		return nil, err
	}

	// Execute statement
	result, err := db.ExecContext(ctx, query, params.Params...)
	if err != nil {
		return nil, err
	}

	// Get affected rows
	rowsAffected, _ := result.RowsAffected()
	lastInsertID, _ := result.LastInsertId()

	return map[string]interface{}{
		"rows_affected":  rowsAffected,
		"last_insert_id": lastInsertID,
	}, nil
}

// executeTransaction executes multiple queries in a transaction
func (t *DatabaseQueryTool) executeTransaction(ctx context.Context, db *sql.DB, params *dbParams) (interface{}, error) {
	if len(params.Transaction) == 0 {
		return nil, agentErrors.New(agentErrors.KindInvalidInput, "transaction requires at least one query")
	}

	// Validate all queries before starting transaction
	for i, query := range params.Transaction {
		if err := sanitizeQuery(query.Query); err != nil {
			return nil, agentErrors.Newf(agentErrors.KindInvalidInput, "invalid query in transaction step %d: %v", i, err)
		}
	}

	// Start transaction
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}

	// Track results
	results := make([]map[string]interface{}, 0)
	totalRowsAffected := int64(0)

	// Execute each query
	for i, query := range params.Transaction {
		result, err := tx.ExecContext(ctx, query.Query, query.Params...)
		if err != nil {
			if rollbackErr := tx.Rollback(); rollbackErr != nil {
				slog.Error("failed to rollback transaction",
					"error", rollbackErr,
					"component", "database_query_tool",
					"operation", "executeTransaction",
					"failed_step", i,
					"original_error", err.Error())
			}
			return map[string]interface{}{
				"error":       err.Error(),
				"failed_step": i,
			}, err
		}

		rowsAffected, _ := result.RowsAffected()
		lastInsertID, _ := result.LastInsertId()
		totalRowsAffected += rowsAffected

		results = append(results, map[string]interface{}{
			"step":           i,
			"rows_affected":  rowsAffected,
			"last_insert_id": lastInsertID,
		})
	}

	// Commit transaction
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	return map[string]interface{}{
		"transaction_results": results,
		"total_rows_affected": totalRowsAffected,
		"queries_executed":    len(params.Transaction),
	}, nil
}

// convertValue converts database values to appropriate Go types
func (t *DatabaseQueryTool) convertValue(val interface{}) interface{} {
	switch v := val.(type) {
	case []byte:
		// Try to parse as JSON
		var jsonVal interface{}
		if err := json.Unmarshal(v, &jsonVal); err == nil {
			return jsonVal
		}
		// Return as string
		return string(v)
	case time.Time:
		return v.Format(time.RFC3339)
	case nil:
		return nil
	default:
		return v
	}
}

// parseDBInput parses the tool input
func (t *DatabaseQueryTool) parseDBInput(input interface{}) (*dbParams, error) {
	var params dbParams

	data, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}

	if err := json.Unmarshal(data, &params); err != nil {
		return nil, err
	}

	// Set defaults
	if params.Operation == "" {
		params.Operation = "query"
	}
	if params.MaxRows == 0 {
		params.MaxRows = t.maxRows
	}
	if params.Timeout == 0 {
		params.Timeout = int(t.timeout.Seconds())
	}

	// Validate required fields
	if params.Connection.Driver == "" {
		return nil, agentErrors.New(agentErrors.KindInvalidInput, "database driver is required")
	}
	if params.Connection.DSN == "" && params.Connection.ConnectionID == "" {
		return nil, agentErrors.New(agentErrors.KindInvalidInput, "either DSN or connection_id is required")
	}

	// Validate operation-specific requirements
	switch params.Operation {
	case "query", "execute":
		if params.Query == "" {
			return nil, agentErrors.New(agentErrors.KindInvalidInput, "query is required for operation")
		}
	case "transaction":
		if len(params.Transaction) == 0 {
			return nil, agentErrors.New(agentErrors.KindInvalidInput, "transaction queries are required")
		}
	}

	return &params, nil
}

// Close closes all database connections
func (t *DatabaseQueryTool) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, db := range t.connections {
		if err := db.Close(); err != nil {
			return agentErrors.Wrapf(err, agentErrors.KindInternal, "failed to close connection %q", id)
		}
	}
	t.connections = make(map[string]*sql.DB)
	return nil
}

type dbParams struct {
	Connection  connectionConfig  `json:"connection"`
	Query       string            `json:"query"`
	Params      []interface{}     `json:"params"`
	Operation   string            `json:"operation"`
	Transaction []transactionStep `json:"transaction"`
	MaxRows     int               `json:"max_rows"`
	Timeout     int               `json:"timeout"`
}

type connectionConfig struct {
	Driver       string `json:"driver"`
	DSN          string `json:"dsn"`
	ConnectionID string `json:"connection_id"`
}

type transactionStep struct {
	Query  string        `json:"query"`
	Params []interface{} `json:"params"`
}
