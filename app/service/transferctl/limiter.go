package transferctl

import (
	"sync"
	"time"

	"spark/app/service/settings"
)

// Throttle 是全局共享的令牌桶限速器：所有 SFTP / FTP 上传、下载、
// 远端复制共享同一个带宽上限，rate <= 0 表示不限速。
type Throttle struct {
	mu     sync.Mutex
	rate   float64 // bytes / second
	burst  float64 // 允许的短时突发量
	tokens float64
	last   time.Time
}

var globalThrottle = &Throttle{}

// RefreshSpeedLimit 从设置表读取传输限速（KB/s）并应用到全局限速器。
// 每次开始传输前调用，使新设置对后续传输生效。
func RefreshSpeedLimit() {
	kb := settings.GetInt(settings.KeyTransferSpeedLimitKB, 0)
	if kb < 0 {
		kb = 0
	}
	globalThrottle.SetRate(float64(kb) * 1024)
}

// ThrottleBytes 消耗 n 字节的全局带宽配额，超出时阻塞等待。
func ThrottleBytes(n int) {
	_ = globalThrottle.wait(n, nil)
}

// ThrottleBytesCtl 与 ThrottleBytes 相同，但在等待配额期间会响应任务暂停
// 与取消：暂停时阻塞等待，取消时立即返回 ErrCanceled。ctl 可为 nil。
func ThrottleBytesCtl(n int, ctl *Control) error {
	return globalThrottle.wait(n, ctl)
}

// SetRate 设置速率（bytes/s）。<=0 表示关闭限速。
func (t *Throttle) SetRate(rate float64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if rate <= 0 {
		t.rate = 0
		t.tokens = 0
		t.last = time.Time{}
		return
	}
	t.rate = rate
	// 允许约 0.25 秒的突发，避免小数据块被逐块卡成固定速率而产生抖动；
	// 低速档（如 1KB/s）突发下限压到 1 秒流量以内，避免一次放出数秒的额度。
	burst := rate / 4
	if burst < 1024 {
		burst = 1024
	}
	if burst > rate {
		burst = rate
	}
	t.burst = burst
	if t.last.IsZero() {
		t.tokens = t.burst
		t.last = time.Now()
	} else if t.tokens > t.burst {
		t.tokens = t.burst
	}
}

// Wait 阻塞直到 n 字节配额可用；多个并发传输共享同一配额。
func (t *Throttle) Wait(n int) {
	_ = t.wait(n, nil)
}

func (t *Throttle) wait(n int, ctl *Control) error {
	if n <= 0 {
		return nil
	}
	t.mu.Lock()
	if t.rate <= 0 {
		t.mu.Unlock()
		return nil
	}
	now := time.Now()
	if !t.last.IsZero() {
		t.tokens += now.Sub(t.last).Seconds() * t.rate
		if t.tokens > t.burst {
			t.tokens = t.burst
		}
	}
	t.last = now
	if t.tokens >= float64(n) {
		t.tokens -= float64(n)
		t.mu.Unlock()
		return nil
	}
	// 预扣配额并计算需要等待的时间：欠额记入令牌桶，后来者的等待时间自然
	// 排在前面请求之后（虚拟完成时刻调度）；等待期间不持锁，其他传输可继续记账。
	need := (float64(n) - t.tokens) / t.rate
	t.tokens -= float64(n)
	t.mu.Unlock()

	deadline := time.Now().Add(time.Duration(need * float64(time.Second)))
	for {
		if ctl != nil {
			if ctl.Canceled() {
				return ErrCanceled
			}
			// 暂停期间阻塞在这里，恢复后再继续等待剩余时间
			if err := ctl.Wait(); err != nil {
				return err
			}
		}
		remain := time.Until(deadline)
		if remain <= 0 {
			return nil
		}
		// 分段睡眠：保证取消/暂停能在一小段时间内生效（大块数据在低速档下
		// 单次等待可能长达数十秒，不能一觉睡到底）。
		slice := remain
		if slice > 100*time.Millisecond {
			slice = 100 * time.Millisecond
		}
		time.Sleep(slice)
	}
}
