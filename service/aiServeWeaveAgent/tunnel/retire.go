package tunnel

import (
	"log/slog"
	"slices"
	"time"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
)

// This file is what happens to a link once the tunnel no longer runs on it,
// because the tunnel moved to another path or because the Control stream broke.
// Its slots take no new request, a running one finishes where it is, and the
// replica is told over the next Control stream, since the old connections may
// be cut without the replica having noticed.
//
// 本文件处理隧道不再运行于其上的链路：隧道迁到了另一条路径，或 Control 流断开。它的槽不再接
// 新请求，运行中的请求在原处完成，并经下一条 Control 流告知副本，因为旧连接可能已断而副本尚未
// 察觉。

// A link the tunnel has left is reported on every new Control stream until the
// replica is known to have read it, for leftLinkNotice at most: by then
// keepalive has ended its connections on the replica's side as well. A tunnel
// that breaks over and over reports the latest leftLinksMax.
//
// 隧道离开的链路会在每条新 Control 流上报告，直到确知副本已读到，最长 leftLinkNotice：到那时
// keepalive 在副本一侧也已结束其连接。反复断开的隧道只报告最近的 leftLinksMax 条。
const (
	leftLinkNotice = 5 * time.Minute
	leftLinksMax   = 32
)

// leftLink is a link the tunnel has left and what to tell the replica about it.
// sent is when it was last written, zero before the first time.
//
// leftLink 是隧道已离开的链路，以及要告知副本的内容。sent 是最近一次写出的时刻，首次之前为零。
type leftLink struct {
	notice *tunnelv1.LinkRetirement
	until  time.Time
	sent   time.Time
}

// lose retires a link whose Control stream broke. Only that stream is known to
// have ended: every slot has one of its own, on another connection, and a
// request running there can still finish while the tunnel reconnects. On a path
// that is really cut, keepalive ends it instead.
//
// lose 让 Control 流断开的链路退役。已知结束的只有这一条流：每个槽都有自己的流，且在另一条
// 连接上，运行中的请求仍可在隧道重连期间完成。路径真的断开时，则由 keepalive 结束它。
func (c *Client) lose(l *link) {
	l.leave()
	c.handOver(l)
	c.announce(l, l.pool.retire(true))
	_ = l.stream.CloseSend()
	c.retireWG.Go(func() { c.finish(l) })
}

// handOver takes l's pool out of service at this end while its requests go on.
//
// handOver 让 l 的槽池在本端不再作为当前槽池，其上的请求继续。
func (c *Client) handOver(l *link) {
	if l.pool == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.retiring = append(c.retiring, l.pool)
	if c.pool == l.pool {
		c.pool = nil
	}
}

// finish waits for the last request on a retired link and closes the link.
//
// finish 等待已退役链路上的最后一个请求，然后关闭链路。
func (c *Client) finish(l *link) {
	c.waitPool(l)
	l.close()
	c.mu.Lock()
	c.retiring = slices.DeleteFunc(c.retiring, func(p *Pool) bool { return p == l.pool })
	c.mu.Unlock()
}

// waitPool blocks until l's retired pool holds no work or l ends. Slots that
// hold none then get drainAckTimeout to close in order, so the end of a last
// response the replica has yet to read is not thrown away.
//
// waitPool 阻塞到 l 已退役的槽池不再有工作，或 l 结束。之后没有工作的槽有 drainAckTimeout 的
// 时间有序关闭，使副本尚未读到的最后一个响应的结尾不被丢弃。
func (c *Client) waitPool(l *link) {
	if l.pool == nil {
		return
	}
	// wait returns false once l has ended.
	// wait 在 l 结束后返回 false。
	wait := func(d time.Duration) bool {
		timer, stop := c.clock.NewTimer(min(d, c.cfg.StatusPollInterval))
		defer stop()
		select {
		case <-l.pool.finished:
		case <-timer:
		case <-l.ctx.Done():
			return false
		}
		return true
	}
	for l.pool.InFlight() > 0 {
		if !wait(c.cfg.StatusPollInterval) {
			return
		}
	}
	deadline := c.clock.Now().Add(drainAckTimeout)
	for l.pool.size() > 0 {
		if remaining := deadline.Sub(c.clock.Now()); remaining <= 0 || !wait(remaining) {
			return
		}
	}
}

// retiringPools returns the pools of links the tunnel has left that may still
// hold work.
//
// retiringPools 返回隧道已离开、但可能仍有工作的链路的槽池。
func (c *Client) retiringPools() []*Pool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.retiring)
}

// announce records that l takes no more requests, for the current Control
// stream or the next one to report.
//
// announce 记录 l 不再接受请求，由当前或下一条 Control 流报告。
func (c *Client) announce(l *link, slots []*tunnelv1.SlotProgress) {
	c.mu.Lock()
	c.left = append(c.left, leftLink{
		notice: &tunnelv1.LinkRetirement{LinkId: l.id, Slots: slots},
		until:  c.clock.Now().Add(leftLinkNotice),
	})
	c.left = slices.Delete(c.left, 0, max(0, len(c.left)-leftLinksMax))
	c.mu.Unlock()
	select {
	case c.leftChanged <- struct{}{}:
	default:
	}
}

// sendLeftLinks tells the replica about every link the tunnel has left lately.
// The replica ignores what it knows already.
//
// sendLeftLinks 把隧道近期离开的每条链路告知副本。副本会忽略它已知道的。
func (c *Client) sendLeftLinks(stream ControlStream) error {
	c.mu.Lock()
	now := c.clock.Now()
	c.left = slices.DeleteFunc(c.left, func(l leftLink) bool { return !now.Before(l.until) })
	for i := range c.left {
		c.left[i].sent = now
	}
	left := slices.Clone(c.left)
	c.mu.Unlock()
	for _, l := range left {
		c.logger.Debug("reporting a link the tunnel has left",
			slog.String("link_id", l.notice.GetLinkId()), slog.Int("slots", len(l.notice.GetSlots())))
		if err := stream.Send(&tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_LinkRetirement{LinkRetirement: l.notice}}); err != nil {
			return err
		}
	}
	return nil
}

// leftLinksRead forgets the links reported before heartbeat, the time of a
// heartbeat the replica has answered: it reads one Control stream in order.
//
// leftLinksRead 忘掉在 heartbeat（副本已应答的某次心跳的时刻）之前报告过的链路：副本按顺序读取
// 同一条 Control 流。
func (c *Client) leftLinksRead(heartbeat time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.left = slices.DeleteFunc(c.left, func(l leftLink) bool {
		return !l.sent.IsZero() && l.sent.UnixMilli() < heartbeat.UnixMilli()
	})
}
