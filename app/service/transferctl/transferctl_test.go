package transferctl

import (
	"testing"
	"time"
)

func TestWaitPauseResume(t *testing.T) {
	c := newControl()
	if err := c.Wait(); err != nil {
		t.Fatalf("未暂停时 Wait 应立即返回：%v", err)
	}

	c.Pause()
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case err := <-done:
		t.Fatalf("暂停时 Wait 应阻塞，却返回 %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	c.Resume()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Resume 后 Wait 应返回 nil：%v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Resume 后 Wait 未唤醒")
	}
}

func TestCancelWakesPaused(t *testing.T) {
	c := newControl()
	c.Pause()
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	time.Sleep(30 * time.Millisecond)
	c.Cancel()
	select {
	case err := <-done:
		if err != ErrCanceled {
			t.Fatalf("取消后应返回 ErrCanceled，实际 %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Cancel 未唤醒暂停中的 Wait")
	}
	if !c.Canceled() {
		t.Fatal("Canceled 应为 true")
	}
	// 取消不可恢复：Resume 后仍返回 ErrCanceled
	c.Resume()
	if err := c.Wait(); err != ErrCanceled {
		t.Fatalf("取消后 Wait 应持续返回 ErrCanceled，实际 %v", err)
	}
}

func TestNilControlNoop(t *testing.T) {
	var c *Control
	if err := c.Wait(); err != nil {
		t.Fatalf("nil Control.Wait 应返回 nil：%v", err)
	}
	c.Pause()
	c.Resume()
	c.Cancel()
	if c.Canceled() || c.Paused() {
		t.Fatal("nil Control 查询应为 false")
	}
}

func TestRegistry(t *testing.T) {
	r := NewRegistry()
	if c := r.Register(""); c != nil {
		t.Fatal("空 taskID 应返回 nil")
	}
	c1 := r.Register("t1")
	c2 := r.Register("t1")
	if c1 != c2 {
		t.Fatal("同一 taskID 应返回同一个控制块")
	}
	if !r.Pause("t1") || !c1.Paused() {
		t.Fatal("Pause 未生效")
	}
	if !r.Resume("t1") || c1.Paused() {
		t.Fatal("Resume 未生效")
	}
	if !r.Cancel("t1") || !c1.Canceled() {
		t.Fatal("Cancel 未生效")
	}
	if r.Pause("missing") || r.Resume("missing") || r.Cancel("missing") {
		t.Fatal("不存在的任务应返回 false")
	}
	r.Release("t1")
	if c := r.lookup("t1"); c != nil {
		t.Fatal("Release 后不应再查到控制块")
	}
	if r.Cancel("") {
		t.Fatal("空 taskID Cancel 应返回 false")
	}
}
