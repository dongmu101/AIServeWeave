package claudecode

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"time"

	"AIServeWeave/service/aiServeWeaveAgent/cliusage"
	"AIServeWeave/service/aiServeWeaveAgent/internal/localstate"
)

// One private file per canonical login directory. A login in that directory
// can change between probes, so never restore on the directory alone.
// 每个登录目录一个私有文件，目录内可切换账号，恢复时还须核对当前登录。
type usageCache struct {
	path string
	last usageRecord
}

type usageRecord struct {
	Login     string         `json:"login_digest"`
	CheckedAt time.Time      `json:"checked_at"`
	Windows   []cachedWindow `json:"windows"`
}

// A missing percentage must never become a real zero after decoding.
// 反序列化时不能把缺失的比例当成真实的零用量。
type cachedWindow struct {
	Name  string    `json:"name"`
	Used  *float64  `json:"used_percent"`
	Reset time.Time `json:"resets_at"`
}

// Allow for clock skew around the longest supported (weekly) window.
// 为最长的周窗口预留时钟偏差。
const maxUsageAge = 8 * 24 * time.Hour

func (c *usageCache) clear() {
	c.last = usageRecord{}
	if c.path != "" {
		if err := os.Remove(c.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("Claude Code quota cache removal failed")
		}
	}
}

func (c *usageCache) loginDigest(status authStatus) string {
	if status.Email == "" || status.OrgID == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(c.path+"\x00"+status.Email+"\x00"+status.OrgID)))
}

func (c *usageCache) record(login string, result cliusage.Account, err error, now time.Time) (cliusage.Account, error) {
	if err != nil {
		return cliusage.Account{}, &cliusage.VerifiedFailure{Cause: err, Previous: c.previous(login, now)}
	}
	result.CheckedAt = now
	if login == "" {
		c.clear()
		return result, nil
	}
	c.last = usageRecord{Login: login, CheckedAt: now}
	for _, w := range result.Windows {
		c.last.Windows = append(c.last.Windows, cachedWindow{Name: w.Name, Used: &w.UsedPercent, Reset: w.ResetsAt})
	}
	if c.path != "" {
		data, encodeErr := json.Marshal(c.last)
		if encodeErr != nil || localstate.WriteFile(c.path, data, 0o600) != nil {
			slog.Warn("Claude Code quota cache write failed")
		}
	}
	return result, nil
}

func (c *usageCache) previous(login string, now time.Time) cliusage.Account {
	if login == "" {
		return cliusage.Account{}
	}
	if c.last.Login == "" && c.path != "" {
		var record usageRecord
		if err := readUsageRecord(c.path, &record); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				slog.Warn("Claude Code quota cache unreadable")
			}
			return cliusage.Account{}
		}
		c.last = record
	}
	r := c.last
	if r.Login != login || r.CheckedAt.IsZero() || r.CheckedAt.After(now) || now.Sub(r.CheckedAt) > maxUsageAge || len(r.Windows) > len(usageWindowNames) {
		c.clear()
		return cliusage.Account{}
	}
	previous := cliusage.Account{CheckedAt: r.CheckedAt}
	for _, w := range r.Windows {
		if !slices.Contains(usageWindowNames, w.Name) || w.Used == nil || *w.Used < 0 || !w.Reset.After(now) || w.Reset.After(r.CheckedAt.Add(maxUsageAge)) {
			continue
		}
		previous.Windows = append(previous.Windows, cliusage.Window{Name: w.Name, UsedPercent: *w.Used, ResetsAt: w.Reset})
	}
	if len(previous.Windows) == 0 {
		c.clear()
	}
	return previous
}

func readUsageRecord(path string, record *usageRecord) error {
	if err := localstate.CheckPrivate(path, false); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	const limit = 8192
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit {
		return errors.New("quota cache too large")
	}
	return json.Unmarshal(data, record)
}
