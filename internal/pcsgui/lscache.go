package pcsgui

import (
	"sync"
	"time"
)

// 本文件实现网盘目录列表的短 TTL 缓存（P1-2）。
//
// 背景：apiLs 每次都直接调上游 FilesDirectoriesList，前端前进 / 后退 / 上下级切换
// 会重复拉取同一目录。这里在后端加一个 5 秒 TTL 的内存缓存：key 为「目录路径 +
// 排序方式」，命中直接返回上次序列化好的响应；所有写操作（新建 / 删除 / 重命名 /
// 移动 / 复制 / 转存 / 回收站恢复等）后整体失效，避免脏数据残留。
//
// 缓存只保存在内存，进程退出即清空，不做持久化；TTL 很短，跨账号切换时由
// 登录 / 退出接口一并清缓存。

const lsCacheTTL = 5 * time.Second

type lsCacheEntry struct {
	at      time.Time
	payload map[string]any
}

type lsCache struct {
	mu  sync.Mutex
	m   map[string]lsCacheEntry
	ttl time.Duration
}

func newLsCache() *lsCache {
	return &lsCache{m: make(map[string]lsCacheEntry), ttl: lsCacheTTL}
}

// get 读取缓存；过期或未命中返回 false。
func (c *lsCache) get(key string) (map[string]any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok || time.Since(e.at) > c.ttl {
		return nil, false
	}
	return e.payload, true
}

// set 写入一条缓存。
func (c *lsCache) set(key string, v map[string]any) {
	c.mu.Lock()
	c.m[key] = lsCacheEntry{at: time.Now(), payload: v}
	c.mu.Unlock()
}

// invalidate 清空全部缓存（写操作 / 账号切换后调用）。
func (c *lsCache) invalidate() {
	c.mu.Lock()
	c.m = make(map[string]lsCacheEntry)
	c.mu.Unlock()
}
