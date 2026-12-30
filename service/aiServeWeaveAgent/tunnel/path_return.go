package tunnel

import (
	"context"
	"log/slog"

	"AIServeWeave/common/runtime"
)

// This file moves a tunnel from the direct network path back to the default
// one without interrupting it. Waiting for an idle moment to reconnect would
// not do: on a slow path a request can be in transit for minutes before this
// Agent sees it, so an idle tunnel may still be carrying work. The new link is
// therefore opened first, and the old one retires the way a rotating slot
// does: a running request finishes where it is, and one that reaches a retired
// slot is sent again by the replica, over the new link.
//
// 本文件让隧道从直连路径返回默认路径而不中断。等到空闲再重连并不可行：慢路径上的请求可能
// 要在途几分钟本 Agent 才看得到，看似空闲的隧道上可能仍有工作。因此先打开新链路，旧链路再
// 像轮换的槽那样退役：运行中的请求在原处完成，到达已退役槽的请求由副本经新链路重发。

// pathReturn is the search for a way back that runs beside one Control stream
// on the direct path. A nil pathReturn searches for nothing.
//
// pathReturn 是与直连路径上某条 Control 流并行的返回过程。nil 表示不寻找。
type pathReturn struct {
	found  chan *defaultLink
	cancel context.CancelFunc
	done   chan struct{}
}

// defaultLink is a link on the default path, ready for the tunnel to move to.
//
// defaultLink 是默认路径上的链路，可供隧道迁移。
type defaultLink struct {
	*link
	over    *fallbackTransport
	carrier *carrier
	timing  *connectTiming
}

func (d *defaultLink) discard() {
	d.link.close()
	d.over.release(d.carrier)
}

// seekDefaultPath starts looking for a way back to the default path. It
// returns nil when the tunnel is on that path already or has only one.
//
// seekDefaultPath 开始寻找返回默认路径的机会。隧道已在默认路径上或只有一条路径时返回 nil。
func (c *Client) seekDefaultPath(ctx, base context.Context) *pathReturn {
	fb, ok := c.transport.(*fallbackTransport)
	if !ok || !fb.canReturn() {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	r := &pathReturn{found: make(chan *defaultLink), cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(r.done)
		for c.sleep(ctx, returnProbeInterval) {
			if !fb.probeDefault(ctx) {
				continue
			}
			d, err := c.openDefaultLink(ctx, base, fb)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				c.logger.Warn("the default network path connects but cannot carry the tunnel; staying on the direct one",
					append([]any{slog.String("error", err.Error())}, disconnectAttrs(err)...)...)
				fb.restartProbes()
				continue
			}
			select {
			case r.found <- d:
			case <-ctx.Done():
				d.discard()
			}
			return
		}
	}()
	return r
}

// links yields the link to move to, at most once.
// links 给出要迁移到的链路，至多一次。
func (r *pathReturn) links() <-chan *defaultLink {
	if r == nil {
		return nil
	}
	return r.found
}

// stop ends the search and waits for it. A link nobody received is closed.
// stop 结束寻找并等待其退出；无人接收的链路会被关闭。
func (r *pathReturn) stop() {
	if r == nil {
		return
	}
	r.cancel()
	<-r.done
}

// openDefaultLink opens a link over the default path beside the current one.
// It must reach the same replica: another one knows neither this tunnel's
// slots nor the requests on them.
//
// openDefaultLink 在当前链路之外经默认路径再打开一条链路。它必须到达同一副本：别的副本既
// 不知道本隧道的槽，也不知道其上的请求。
func (c *Client) openDefaultLink(ctx, base context.Context, fb *fallbackTransport) (*defaultLink, error) {
	carrier, err := carry(fb.open[0])
	if err != nil {
		return nil, err
	}
	timing := &connectTiming{started: c.clock.Now()}
	l, err := c.openLink(ctx, base, func(ctx context.Context) (ControlStream, error) {
		return fb.openControl(ctx, carrier)
	}, timing)
	if err != nil {
		fb.release(carrier)
		return nil, err
	}
	d := &defaultLink{link: l, over: fb, carrier: carrier, timing: timing}
	if l.ack == nil {
		d.discard()
		return nil, ctx.Err()
	}
	if l.ack.GetReplicaId() != c.ReplicaID() {
		d.discard()
		return nil, &runtime.RuntimeError{
			Code:      runtime.ErrorConnection,
			Operation: clientOperation,
			Message:   "the default network path reaches another gateway replica",
			Retryable: true,
		}
	}
	return d, nil
}

// moveTo makes next the tunnel's link and retires old behind it. The old
// Control stream closes at once, since the replica hears the node on the new
// one. The old slots stay in service until the new link has its minimum slots
// parked, since the replica refuses a request at once when no slot is idle, and
// the direct connections close once the last request on them has finished.
//
// moveTo 让 next 成为隧道的链路，旧链路随后退役。旧 Control 流立即关闭，因为副本已能从新流
// 得知节点。旧槽在新链路停放满最低数量的槽之前继续服务，因为没有空闲槽时副本会立即拒绝
// 请求；直连连接在其上最后一个请求完成后关闭。
func (c *Client) moveTo(next *defaultLink, old *link) error {
	if err := next.over.adopt(next.carrier); err != nil {
		next.discard()
		return err
	}
	c.linked(next.link, next.timing)
	c.logger.Info("the default network path has recovered; moved the tunnel back to it",
		slog.Int("inflight", c.inFlight()))

	c.handOver(old)
	_ = old.stream.CloseSend()
	c.retireWG.Go(func() {
		select {
		case <-next.ready:
		case <-next.gone:
		}
		if old.pool != nil {
			c.announce(old, old.pool.retire(false))
		}
		c.waitControlEnd(old.ctx, old.reader, drainAckTimeout)
		c.finish(old)
		c.logger.Debug("the direct network path is no longer in use")
	})
	return nil
}
