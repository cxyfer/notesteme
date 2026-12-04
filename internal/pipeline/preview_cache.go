package pipeline

import (
	"container/list"
	"context"
	"sync"
)

const (
	// maxPreviews 是每個 Pipeline 實例同時進行的樣式預覽（ffmpeg）數量上限。
	maxPreviews = 2
	// maxPreviewCacheEntries、maxPreviewCacheBytes 與 maxPreviewCacheEntryBytes 限制合成畫布預覽快取的記憶體用量。
	maxPreviewCacheEntries    = 64
	maxPreviewCacheBytes      = 16 << 20 // 16 MiB
	maxPreviewCacheEntryBytes = 2 << 20  // 2 MiB
)

type previewCacheEntry struct {
	key [32]byte
	png []byte // 唯讀不可變切片
}

type previewFlight struct {
	done      chan struct{}
	waiters   int
	cancelled bool
	cancel    context.CancelFunc
	res       PreviewResult
	err       error
}

// previewCache 是每個 Pipeline 實例獨立持有的有界 LRU 快取，並提供同鍵進行中請求合併（singleflight）。
type previewCache struct {
	mu       sync.Mutex
	ll       *list.List
	entries  map[[32]byte]*list.Element
	bytes    int
	inflight map[[32]byte]*previewFlight

	maxEntries    int
	maxBytes      int
	maxEntryBytes int

	// onWaiterCanceled 僅供單元測試同步阻塞於 ctx.Done() 進鎖之前，驗證舊等待者絕不誤刪新 flight。
	onWaiterCanceled func()
}

func newPreviewCache() *previewCache {
	return newPreviewCacheWithLimits(maxPreviewCacheEntries, maxPreviewCacheBytes, maxPreviewCacheEntryBytes)
}

func newPreviewCacheWithLimits(maxEntries, maxBytes, maxEntryBytes int) *previewCache {
	return &previewCache{
		ll:            list.New(),
		entries:       make(map[[32]byte]*list.Element),
		inflight:      make(map[[32]byte]*previewFlight),
		maxEntries:    maxEntries,
		maxBytes:      maxBytes,
		maxEntryBytes: maxEntryBytes,
	}
}

// getOrRender 查詢快取或合併同鍵進行中的渲染；獨立背景 worker 持有 previewSlots 至退出，
// 確保 leader 與 follower 都能即時響應各自的 ctx.Done()，且按指標比對避免誤刪後續新建立的 flight。
func (c *previewCache) getOrRender(
	ctx context.Context,
	key [32]byte,
	slots chan struct{},
	render func(renderCtx context.Context) (PreviewResult, error),
) (PreviewResult, error) {
	if err := ctx.Err(); err != nil {
		return PreviewResult{}, err
	}

	c.mu.Lock()
	if el, ok := c.entries[key]; ok {
		c.ll.MoveToFront(el)
		png := el.Value.(*previewCacheEntry).png
		c.mu.Unlock()
		return PreviewResult{PNG: png, FrameSource: "canvas", CaptionSource: "sample"}, nil
	}
	flight, ok := c.inflight[key]
	if ok {
		flight.waiters++
		c.mu.Unlock()
	} else {
		renderCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		flight = &previewFlight{
			done:    make(chan struct{}),
			waiters: 1,
			cancel:  cancel,
		}
		c.inflight[key] = flight
		c.mu.Unlock()

		go func() {
			defer cancel()
			var res PreviewResult
			var err error
			if slots != nil {
				select {
				case slots <- struct{}{}:
					defer func() { <-slots }()
				case <-renderCtx.Done():
					err = renderCtx.Err()
				}
			}
			if err == nil {
				res, err = render(renderCtx)
			}

			c.mu.Lock()
			if c.inflight[key] == flight {
				delete(c.inflight, key)
			}
			if err == nil && !flight.cancelled && len(res.PNG) > 0 && len(res.PNG) <= c.maxEntryBytes {
				c.putLocked(key, res.PNG)
			}
			flight.res = res
			flight.err = err
			close(flight.done)
			c.mu.Unlock()
		}()
	}

	select {
	case <-flight.done:
		return flight.res, flight.err
	case <-ctx.Done():
		if c.onWaiterCanceled != nil {
			c.onWaiterCanceled()
		}
		c.mu.Lock()
		flight.waiters--
		if flight.waiters == 0 && !flight.cancelled {
			flight.cancelled = true
			if c.inflight[key] == flight {
				delete(c.inflight, key)
			}
			flight.cancel()
		}
		c.mu.Unlock()
		return PreviewResult{}, ctx.Err()
	}
}

func (c *previewCache) putLocked(key [32]byte, png []byte) {
	if len(png) > c.maxEntryBytes || len(png) > c.maxBytes {
		return
	}
	if el, ok := c.entries[key]; ok {
		entry := el.Value.(*previewCacheEntry)
		c.bytes -= len(entry.png)
		entry.png = png
		c.bytes += len(png)
		c.ll.MoveToFront(el)
	} else {
		el := c.ll.PushFront(&previewCacheEntry{key: key, png: png})
		c.entries[key] = el
		c.bytes += len(png)
	}
	for c.ll.Len() > c.maxEntries || c.bytes > c.maxBytes {
		oldest := c.ll.Back()
		if oldest == nil {
			break
		}
		entry := oldest.Value.(*previewCacheEntry)
		c.ll.Remove(oldest)
		delete(c.entries, entry.key)
		c.bytes -= len(entry.png)
	}
}
