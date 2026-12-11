package document

import (
	"context"

	"github.com/kart-io/goagent/core/observe"
	"github.com/kart-io/goagent/errors"
	"github.com/kart-io/goagent/interfaces"
)

// EventTypeLoader is the observe event type emitted by document loaders.
// Event paths name the loader, such as "text" or "load_and_split/web";
// events never carry file paths or URLs.
const EventTypeLoader = "document_loader"

// DocumentLoader 文档加载器接口
//
// 负责从各种来源加载文档,支持单独加载或加载后分割
type DocumentLoader interface {
	// Load 加载文档
	Load(ctx context.Context) ([]*interfaces.Document, error)

	// LoadAndSplit 加载并分割文档
	LoadAndSplit(ctx context.Context, splitter TextSplitter) ([]*interfaces.Document, error)

	// GetMetadata 获取加载器元数据
	GetMetadata() map[string]interface{}
}

// BaseDocumentLoader 基础文档加载器
//
// 提供默认的 LoadAndSplit 实现
type BaseDocumentLoader struct {
	metadata map[string]interface{}
}

// NewBaseDocumentLoader 创建基础加载器
func NewBaseDocumentLoader(metadata map[string]interface{}) *BaseDocumentLoader {
	if metadata == nil {
		metadata = make(map[string]interface{})
	}
	return &BaseDocumentLoader{
		metadata: metadata,
	}
}

// GetMetadata 获取元数据
func (l *BaseDocumentLoader) GetMetadata() map[string]interface{} {
	return l.metadata
}

// LoadAndSplit 默认实现:先加载后分割
func (l *BaseDocumentLoader) LoadAndSplit(
	ctx context.Context,
	loader DocumentLoader,
	splitter TextSplitter,
) (_ []*interfaces.Document, err error) {
	ctx, end := observe.Start(ctx, observe.Event{Type: EventTypeLoader, Path: "load_and_split"})
	defer endLoad(end, &err, "load_and_split")

	// 加载文档
	docs, err := loader.Load(ctx)
	if err != nil {
		return nil, err
	}

	// 分割文档
	if splitter != nil {
		docs, err = splitter.SplitDocuments(docs)
		if err != nil {
			return nil, err
		}
	}

	return docs, nil
}

// endLoad 结束一段加载观察；panic 时记为 PanicError 失败事件后原样重新抛出，不吞成错误返回值。
// 须直接用 defer 调用，recover 才能生效。
func endLoad(end func(error, bool), err *error, path string) {
	if v := recover(); v != nil {
		end(errors.NewPanicError("文档加载器 "+path, v), false)
		panic(v)
	}
	end(*err, false)
}
