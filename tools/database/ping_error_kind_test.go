package database

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/lib/pq"
	"github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"

	agentErrors "github.com/kart-io/goagent/errors"
)

// Ping 失败中服务端暂时不可用的情形可重试，来自工具参数的错误（凭据、DSN、主机名拼错）重试无用。
func TestPingErrorKind(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want agentErrors.Kind
	}{
		{"连接被拒", &net.OpError{Op: "dial", Err: errors.New("connection refused")}, agentErrors.KindUnavailable},
		{"超时", context.DeadlineExceeded, agentErrors.KindUnavailable},
		{"坏连接", driver.ErrBadConn, agentErrors.KindUnavailable},
		{"服务端中途断开", io.EOF, agentErrors.KindUnavailable},
		{"读到一半断开", fmt.Errorf("read: %w", io.ErrUnexpectedEOF), agentErrors.KindUnavailable},
		{"mysql 连接失效", mysql.ErrInvalidConn, agentErrors.KindUnavailable},
		{"mysql 连接数已满", &mysql.MySQLError{Number: 1040}, agentErrors.KindUnavailable},
		{"mysql 服务端关闭中", &mysql.MySQLError{Number: 1053}, agentErrors.KindUnavailable},
		{"mysql 用户连接数已满", &mysql.MySQLError{Number: 1203}, agentErrors.KindUnavailable},
		{"mysql 主机被封锁", &mysql.MySQLError{Number: 1129}, agentErrors.KindInvalidInput},
		{"mysql 密码错误", &mysql.MySQLError{Number: 1045}, agentErrors.KindInvalidInput},
		{"postgres 启动中", &pq.Error{Code: "57P03"}, agentErrors.KindUnavailable},
		{"postgres 连接数已满", &pq.Error{Code: "53300"}, agentErrors.KindUnavailable},
		{"postgres 密码错误", &pq.Error{Code: "28P01"}, agentErrors.KindInvalidInput},
		{"postgres 库不存在", &pq.Error{Code: "3D000"}, agentErrors.KindInvalidInput},
		{"sqlite 忙", sqlite3.Error{Code: sqlite3.ErrBusy}, agentErrors.KindUnavailable},
		{"sqlite 打不开", sqlite3.Error{Code: sqlite3.ErrCantOpen}, agentErrors.KindInvalidInput},
		{"主机名不存在", &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "dbx", IsNotFound: true}}, agentErrors.KindInvalidInput},
		{"DNS 暂时失败", &net.DNSError{Err: "server misbehaving", Name: "db", IsTemporary: true}, agentErrors.KindUnavailable},
		{"其他错误", errors.New("unknown"), agentErrors.KindInvalidInput},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, pingErrorKind(tt.err))
		})
	}
}
