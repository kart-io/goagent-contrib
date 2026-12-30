//go:build cgo

package database

import (
	"context"
	"database/sql"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kart-io/goagent/interfaces"
)

func queryOrders(tool *DatabaseQueryTool, dsn, id string) error {
	_, err := tool.Execute(context.Background(), &interfaces.ToolInput{Args: map[string]any{
		"connection": map[string]any{"driver": "sqlite", "dsn": dsn, "connection_id": id},
		"query":      "SELECT 1",
	}})
	return err
}

// 未命名的连接不会再被用到，调用结束就须关闭。每个未关闭的 sql.DB 至少占一个 goroutine。
func TestUnnamedConnectionsClosed(t *testing.T) {
	tool := NewDatabaseQueryTool()
	defer tool.Close()
	before := runtime.NumGoroutine()
	for range 20 {
		require.NoError(t, queryOrders(tool, ":memory:", ""))
	}
	require.Eventually(t, func() bool { return runtime.NumGoroutine() < before+10 }, 5*time.Second, 10*time.Millisecond)
	require.Empty(t, tool.connections)
}

// 多个会话共用一个工具实例，首次使用同一标识时只能留下一个连接。
func TestConcurrentConnections(t *testing.T) {
	tool := NewDatabaseQueryTool()
	defer tool.Close()
	dsn := filepath.Join(t.TempDir(), "订单.db")
	var wg sync.WaitGroup
	errs := make([]error, 16)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = queryOrders(tool, dsn, []string{"orders", "users"}[i%2])
		}()
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	require.Len(t, tool.connections, 2)
}

// 失效的缓存连接被替换后须关闭，并由新连接接替。
func TestDeadConnectionReplaced(t *testing.T) {
	tool := NewDatabaseQueryTool()
	defer tool.Close()
	dead, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	require.NoError(t, dead.Close())
	tool.connections["orders"] = dead
	require.NoError(t, queryOrders(tool, ":memory:", "orders"))
	require.NotSame(t, dead, tool.connections["orders"])
}

// 连接全被占用时 Ping 会超时，但连接并未失效：不能关闭它，否则排队的查询失败。
func TestBusyConnectionKept(t *testing.T) {
	t.Parallel()
	tool := NewDatabaseQueryTool()
	defer tool.Close()
	config := connectionConfig{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "订单.db"), ConnectionID: "orders"}
	db, err := tool.getConnection(config)
	require.NoError(t, err)
	for range maxOpenConns {
		conn, err := db.Conn(context.Background())
		require.NoError(t, err)
		defer conn.Close()
	}
	again, err := tool.getConnection(config)
	require.NoError(t, err)
	require.Same(t, db, again)
}
