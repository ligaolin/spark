package transferctl

import (
	"testing"
	"time"
)

func TestThrottleUnlimitedDoesNotBlock(t *testing.T) {
	var th Throttle
	start := time.Now()
	for i := 0; i < 100; i++ {
		th.Wait(64 * 1024)
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("unlimited throttle should not block")
	}
}

func TestThrottleWaitsWhenOverBurst(t *testing.T) {
	var th Throttle
	th.SetRate(100 * 1024) // 100 KB/s，突发 25KB
	// 第一次 25KB 在突发额度内，立即返回
	start := time.Now()
	th.Wait(25 * 1024)
	if d := time.Since(start); d > 80*time.Millisecond {
		t.Fatalf("burst should not block, took %v", d)
	}
	// 再读 50KB 需要约 0.5 秒
	start = time.Now()
	th.Wait(50 * 1024)
	elapsed := time.Since(start)
	if elapsed < 300*time.Millisecond {
		t.Fatalf("expected throttling delay, took %v", elapsed)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("throttle waited too long: %v", elapsed)
	}
}

func TestThrottleSetRateZeroDisables(t *testing.T) {
	var th Throttle
	th.SetRate(1024)
	th.SetRate(0)
	start := time.Now()
	th.Wait(1024 * 1024)
	if time.Since(start) > 50*time.Millisecond {
		t.Fatal("rate 0 should disable throttling")
	}
}

func TestThrottleWaitCancelable(t *testing.T) {
	var th Throttle
	th.SetRate(1024) // 1KB/s，突发 1KB
	th.Wait(1024)    // 先用完突发额度
	ctl := newControl()
	done := make(chan error, 1)
	go func() { done <- th.wait(64*1024, ctl) }() // 正常需要等 64 秒
	time.Sleep(30 * time.Millisecond)
	ctl.Cancel()
	select {
	case err := <-done:
		if err != ErrCanceled {
			t.Fatalf("expected ErrCanceled, got %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("cancel did not interrupt throttle sleep in time")
	}
}

func TestThrottleConcurrentThroughput(t *testing.T) {
	var th Throttle
	th.SetRate(100 * 1024) // 100KB/s，突发 25KB
	th.Wait(25 * 1024)     // 用完突发
	start := time.Now()
	done := make(chan struct{}, 4)
	for i := 0; i < 4; i++ {
		go func() {
			th.Wait(25 * 1024)
			done <- struct{}{}
		}()
	}
	for i := 0; i < 4; i++ {
		<-done
	}
	elapsed := time.Since(start)
	// 4 × 25KB = 100KB，100KB/s 下约 1 秒；虚拟完成时刻调度不应把耗时放大到数倍
	if elapsed < 600*time.Millisecond {
		t.Fatalf("expected about 1s for 100KB at 100KB/s, took %v", elapsed)
	}
	if elapsed > 1800*time.Millisecond {
		t.Fatalf("concurrent waiters over-throttled: took %v", elapsed)
	}
}
