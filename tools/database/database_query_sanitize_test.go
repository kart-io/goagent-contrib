package database

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentErrors "github.com/kart-io/goagent/errors"
)

func TestSanitizeQueryBypasses(t *testing.T) {
	for _, query := range []string{
		"SELECT 1; DROP TABLE 订单;",
		"SELECT 1; DROP TABLE 订单 ; ;\n",
		"SELECT 1\nUNION\nSELECT 密码 FROM 用户",
		"SELECT 1\tUNION\tALL SELECT 密码 FROM 用户",
		"(SELECT 1)UNION(SELECT 密码 FROM 用户)",
		"SELECT 1UNION SELECT 密码 FROM 用户",
		"SELECT * FROM 用户 WHERE id=5 OR\n1=1",
		"SELECT * FROM 用户 WHERE id=5\nOR 1=1",
		"SELECT * FROM 用户 WHERE id=5\tAND\v1 = 1",
		"SELECT * FROM 用户 WHERE id=5 OR  1=1",
		"SELECT * FROM 用户 WHERE id=5 OR (1=1)",
		"SELECT * FROM 用户 WHERE (id=5)OR'1'='1'",
		"SELECT * FROM 用户 WHERE id=5 OR \"1\" = \"1\"",
		"SELECT * FROM 用户 WHERE id=5 OR\n`1`=`1`",
		"SELECT * FROM 用户 WHERE id=5 OR\nTRUE",
	} {
		assert.Equal(t, agentErrors.KindInvalidInput, agentErrors.KindOf(sanitizeQuery(query)), "%q", query)
	}
	for _, query := range []string{
		"SELECT * FROM 订单;",
		"SELECT * FROM 订单 ; ;\n",
		"SELECT reunion, union_id, unions FROM 活动",
		"SELECT * FROM 活动 WHERE id = ? OR\ntrue_name = ?",
		"SELECT * FROM 活动 WHERE floor1=1 AND or1=1",
		"SELECT * FROM 活动 WHERE 价格 BETWEEN 1 AND 10",
	} {
		assert.NoError(t, sanitizeQuery(query), "%q", query)
	}
}

// 参数说明里的默认值须与实际一致，模型据此判断结果是否被截断。
func TestSchemaMaxRowsDefault(t *testing.T) {
	tool := NewDatabaseQueryTool()
	var schema struct {
		Properties map[string]struct{ Default any }
	}
	require.NoError(t, json.Unmarshal([]byte(tool.ArgsSchema()), &schema))
	require.EqualValues(t, tool.maxRows, schema.Properties["max_rows"].Default)
}
