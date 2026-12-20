// Package transferctl 管理可暂停 / 继续 / 取消的传输任务控制块。
//
// 前端为每个传输批次生成一个 taskID，传给 SFTP / FTP 的 Upload / Download；
// 后端在读写循环里调用 Control.Wait()：暂停时阻塞、取消时返回 ErrCanceled，
// 从而在原位暂停（保留断点续传进度）或中断传输。
package transferctl

import (
	"errors"
	"sync"
)

// ErrCanceled 表示传输已被用户取消。
var ErrCanceled = errors.New("传输已取消")

// Control 是单个任务的暂停/取消状态，可被多个 goroutine 安全使用。
type Control struct {
	mu       sync.Mutex
	cond     *sync.Cond
	paused   bool
	canceled bool
}

func newControl() *Control {
	c := &Control{}
	c.cond = sync.NewCond(&c.mu)
	return c
}

// Wait 在暂停状态下阻塞，直到继续或取消；取消时返回 ErrCanceled。
func (c *Control) Wait() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.paused && !c.canceled {
		c.cond.Wait()
	}
	if c.canceled {
		return ErrCanceled
	}
	return nil
}

// Pause 暂停（幂等）。
func (c *Control) Pause() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.paused = true
	c.mu.Unlock()
}

// Resume 继续（幂等；已取消则保持取消）。
func (c *Control) Resume() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.paused = false
	c.cond.Broadcast()
	c.mu.Unlock()
}

// Cancel 取消并唤醒所有等待者（不可恢复）。
func (c *Control) Cancel() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.canceled = true
	c.paused = false
	c.cond.Broadcast()
	c.mu.Unlock()
}

// Canceled 返回是否已取消。
func (c *Control) Canceled() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.canceled
}

// Paused 返回是否处于暂停状态。
func (c *Control) Paused() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.paused
}

// Registry 保存 taskID → Control 的映射。
type Registry struct {
	mu sync.Mutex
	m  map[string]*Control
}

// NewRegistry 创建空注册表。
func NewRegistry() *Registry {
	return &Registry{m: make(map[string]*Control)}
}

// Register 返回 taskID 对应的控制块（不存在则创建）。空的 taskID 返回 nil
// （表示不做暂停/取消控制，走原先的无阻塞路径）。
func (r *Registry) Register(taskID string) *Control {
	if taskID == "" || r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil {
		r.m = make(map[string]*Control)
	}
	if c, ok := r.m[taskID]; ok {
		return c
	}
	// 防止异常调用方从不释放导致无限增长：超过 512 个时清理已取消的旧条目
	if len(r.m) >= 512 {
		for id, c := range r.m {
			if c.Canceled() {
				delete(r.m, id)
			}
		}
	}
	c := newControl()
	r.m[taskID] = c
	return c
}

// Release 删除任务控制块（批次结束时由前端调用）。
func (r *Registry) Release(taskID string) {
	if taskID == "" || r == nil {
		return
	}
	r.mu.Lock()
	delete(r.m, taskID)
	r.mu.Unlock()
}

// Pause marks the task as paused. It returns true when the task exists.
func (r *Registry) Pause(taskID string) bool {
	c := r.lookup(taskID)
	if c == nil {
		return false
	}
	c.Pause()
	return true
}

// Resume marks the task as running again.
func (r *Registry) Resume(taskID string) bool {
	c := r.lookup(taskID)
	if c == nil {
		return false
	}
	c.Resume()
	return true
}

// Cancel requests cancellation of the task.
func (r *Registry) Cancel(taskID string) bool {
	c := r.lookup(taskID)
	if c == nil {
		return false
	}
	c.Cancel()
	return true
}

func (r *Registry) lookup(taskID string) *Control {
	if taskID == "" || r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.m[taskID]
}
