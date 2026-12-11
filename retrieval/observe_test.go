package retrieval

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kart-io/goagent/core/observe"
	"github.com/kart-io/goagent/interfaces"
)

type eventLog struct{ events []observe.Event }

func (l *eventLog) Observe(_ context.Context, e observe.Event) { l.events = append(l.events, e) }

// Invoke 发出 retriever 生命周期事件，Path 为检索器名称；检索实现拿到的是带观察路径的子上下文。
func TestRetrieverObserveEvents(t *testing.T) {
	retrieveErr := errors.New("检索失败")
	tests := []struct {
		name    string
		fail    error
		want    []string
		wantErr error
	}{
		{"成功", nil, []string{"retriever_start", "retriever_end"}, nil},
		{"失败", retrieveErr, []string{"retriever_start", "retriever_error"}, retrieveErr},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := &eventLog{}
			var inner []observe.Event
			r := NewFuncRetriever(func(ctx context.Context, _ string) ([]*interfaces.Document, error) {
				observe.Emit(ctx, observe.Event{Type: "probe"})
				inner = append(inner, log.events[len(log.events)-1])
				return nil, tt.fail
			})
			r.Name = "kb"
			_, err := r.Invoke(observe.WithObserver(context.Background(), log), "q")
			require.ErrorIs(t, err, tt.wantErr)
			types := []string{log.events[0].Type, log.events[len(log.events)-1].Type}
			assert.Equal(t, tt.want, types)
			for _, e := range log.events {
				if e.Type != "probe" {
					assert.Equal(t, "kb", e.Path)
				}
			}
			require.Len(t, inner, 1)
			assert.Equal(t, "kb", inner[0].Path)
			if tt.fail != nil {
				assert.Equal(t, observe.ErrorKindExecution, log.events[len(log.events)-1].ErrorKind)
			}
		})
	}
}

// 观察者 panic 不改变检索结果：只读观察不能替换返回值。
func TestRetrieverObserverPanicKeepsResult(t *testing.T) {
	ctx := observe.WithObserver(context.Background(), observe.ObserverFunc(func(context.Context, observe.Event) { panic("观察者 panic") }))
	want := []*interfaces.Document{{ID: "a"}}
	docs, err := NewFuncRetriever(func(context.Context, string) ([]*interfaces.Document, error) { return want, nil }).Invoke(ctx, "q")
	require.NoError(t, err)
	assert.Equal(t, want, docs)

	retrieveErr := errors.New("检索失败")
	_, err = NewFuncRetriever(func(context.Context, string) ([]*interfaces.Document, error) { return nil, retrieveErr }).Invoke(ctx, "q")
	require.ErrorIs(t, err, retrieveErr)
}

// 检索实现 panic 时记为 panic 失败事件，panic 原样继续向上抛出，不被吞成错误返回值。
func TestRetrieverPanicObservedAsError(t *testing.T) {
	log := &eventLog{}
	r := NewFuncRetriever(func(context.Context, string) ([]*interfaces.Document, error) { panic("retriever boom") })
	r.Name = "kb"
	require.PanicsWithValue(t, "retriever boom", func() {
		_, _ = r.Invoke(observe.WithObserver(context.Background(), log), "q")
	})
	require.Len(t, log.events, 2)
	last := log.events[1]
	assert.Equal(t, "retriever_error", last.Type)
	assert.Equal(t, observe.ErrorKindPanic, last.ErrorKind)
}

// 未命名的检索器以 retriever 作观察路径，不发出空路径事件。
func TestRetrieverEmptyNameObservePath(t *testing.T) {
	log := &eventLog{}
	r := NewFuncRetriever(func(context.Context, string) ([]*interfaces.Document, error) { return nil, nil })
	r.Name = ""
	_, err := r.Invoke(observe.WithObserver(context.Background(), log), "q")
	require.NoError(t, err)
	require.Len(t, log.events, 2)
	for _, e := range log.events {
		assert.Equal(t, "retriever", e.Path)
	}
}
