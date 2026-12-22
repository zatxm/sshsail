package app

import (
	"time"

	"github.com/zatxm/fego/v26/ui"
)

const zCacheMaxMinutes = 24 * 60

// Compare only the lead's measured inputs. A different mix of workers can
// change the aggregate percentage even when the lead reused its entire prefix.
type zCodeCache struct {
	Model  string  `json:",omitempty"`
	Input  int64   `json:",omitempty"`
	Read   int64   `json:",omitempty"`
	Until  int64   `json:",omitempty"`
	Reset  string  `json:",omitempty"`
	Drop   string  `json:",omitempty"`
	Points float64 `json:",omitempty"`
}

func (c *zCodeCache) compare(prev zCodeCache, start time.Time) {
	c.Drop, c.Points = "", 0
	if prev.Input <= 0 || c.Input <= 0 {
		return
	}
	diff := 100*float64(prev.Read)/float64(prev.Input) - 100*float64(c.Read)/float64(c.Input)
	if diff < 10 {
		return
	}
	c.Points = diff
	switch {
	case c.Reset != "":
		c.Drop = c.Reset
	case prev.Until > 0 && start.Unix() >= prev.Until:
		c.Drop = "上轮缓存预计已到期"
	case c.Read >= prev.Read:
		c.Drop = "新增输入较多，缓存读取量未减少"
	default:
		c.Drop = "缓存读取量减少，原因未报告"
	}
}

// Refresh one small label, only while the last conversation is visible.
func (a *workspace) zCacheClock(label *ui.Element, until int64, generation uint64) func() {
	var stop func()
	var tick func()
	tick = func() {
		if generation != a.aiGeneration || !a.aiPaneOpen {
			return
		}
		left := until - time.Now().Unix()
		if left <= 0 {
			label.Hidden(true)
			return
		}
		if left > 60 {
			label.SetText(a.trf("缓存约 %d 分钟", (left+59)/60)).Hidden(false)
			stop = a.w.After(time.Duration((left-1)%60+1)*time.Second, tick)
		} else {
			label.SetText(a.trf("缓存约 %s", zClock(int(left)))).Hidden(false)
			stop = a.w.After(time.Second, tick)
		}
	}
	tick()
	return func() {
		if stop != nil {
			stop()
		}
	}
}
