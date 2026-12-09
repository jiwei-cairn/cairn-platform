// events.go — 监管事件流水（EventLog 表倒序 + 服务名）。
package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jiwei-cairn/cairn-platform/internal/logx"
	"github.com/jiwei-cairn/cairn-platform/internal/store"

	"gorm.io/gorm"
)

// eventRetention 监管事件保留时长。更早的在启动时和之后定期删除。
const eventRetention = 30 * 24 * time.Hour

// eventPruneEvery 保留清理的间隔。事件量不大，数小时一轮即可。
const eventPruneEvery = 6 * time.Hour

// eventListDefault 未指定条数时返回的条数。
const eventListDefault = 200

// EventView 是事件流的一条记录。
type EventView struct {
	Level       string `json:"level"`
	Type        string `json:"type"`
	ServiceID   int    `json:"serviceId"`
	ServiceName string `json:"serviceName"`
	Message     string `json:"message"`
	At          int64  `json:"at"`
}

// ListEvents GET /api/events：EventLog 倒序。
//
// 查询：service 为空表示全部，platform 表示不属于某个服务的记录，正整数为服务 id。
// level 为空或 all 表示不限；warn+ 表示警告和错误；info、warn、error 为精确级别。
func (s *Server) ListEvents(w http.ResponseWriter, r *http.Request) {
	limit := eventListDefault
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= eventListDefault {
		limit = v
	}
	q := s.DB.Model(&store.EventLog{}).Order("id desc").Limit(limit)
	q, err := filterEvents(q, r)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	var rows []store.EventLog
	if err := q.Find(&rows).Error; err != nil {
		// 读取出错不能当成「暂无事件」：否则数据库故障时页面显示一切正常。
		fail(w, http.StatusInternalServerError, "读取事件失败: "+err.Error())
		return
	}
	if len(rows) == 0 {
		ok(w, []EventView{})
		return
	}
	// 旧记录没有写下服务名时，用当前服务表补。已卸载且当时没记名的，显示「已删除的服务」。
	idSet := make(map[int]struct{}, len(rows))
	for _, row := range rows {
		if row.ServiceID > 0 && strings.TrimSpace(row.ServiceName) == "" {
			idSet[row.ServiceID] = struct{}{}
		}
	}
	names := make(map[int]string, len(idSet))
	if len(idSet) > 0 {
		ids := make([]int, 0, len(idSet))
		for id := range idSet {
			ids = append(ids, id)
		}
		type nameRow struct {
			ID   int
			Name string
		}
		var svcs []nameRow
		s.DB.Model(&store.Service{}).Select("id, name").Where("id IN ?", ids).Scan(&svcs)
		for _, d := range svcs {
			names[d.ID] = d.Name
		}
	}
	out := make([]EventView, 0, len(rows))
	for _, row := range rows {
		out = append(out, EventView{
			Level: row.Level, Type: row.Type, ServiceID: row.ServiceID,
			ServiceName: eventServiceName(row, names),
			Message:     row.Message, At: row.CreatedAt.UnixMilli(),
		})
	}
	ok(w, out)
}

func filterEvents(q *gorm.DB, r *http.Request) (*gorm.DB, error) {
	switch svc := strings.TrimSpace(r.URL.Query().Get("service")); svc {
	case "", "all":
	case "platform":
		q = q.Where("service_id = ?", 0)
	default:
		id, err := strconv.Atoi(svc)
		if err != nil || id <= 0 {
			return nil, errBadEventFilter("service 需要是服务 id 或 platform")
		}
		q = q.Where("service_id = ?", id)
	}
	switch level := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("level"))); level {
	case "", "all":
	case "warn+":
		q = q.Where("level IN ?", []string{"warn", "error"})
	case "info", "warn", "error":
		q = q.Where("level = ?", level)
	default:
		return nil, errBadEventFilter("level 需要是 all、warn+、info、warn 或 error")
	}
	return q, nil
}

type errBadEventFilter string

func (e errBadEventFilter) Error() string { return string(e) }

func eventServiceName(row store.EventLog, joined map[int]string) string {
	if name := strings.TrimSpace(row.ServiceName); name != "" {
		return name
	}
	if name := strings.TrimSpace(joined[row.ServiceID]); name != "" {
		return name
	}
	if row.ServiceID == 0 {
		return "平台"
	}
	return "已删除的服务"
}

// StartEventPrune 启动时清一次超过保留期的监管事件，之后定期再清。
// ctx 取消（平台关闭）后停止。
func StartEventPrune(ctx context.Context, db *gorm.DB) {
	if db == nil {
		return
	}
	pruneEventLog(db)
	go func() {
		t := time.NewTicker(eventPruneEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				pruneEventLog(db)
			}
		}
	}()
}

func pruneEventLog(db *gorm.DB) {
	cutoff := time.Now().Add(-eventRetention)
	res := db.Where("created_at < ?", cutoff).Delete(&store.EventLog{})
	if res.Error != nil {
		logx.Module("api").Warn("清理过期监管事件失败", "err", res.Error)
		return
	}
	if res.RowsAffected > 0 {
		logx.Module("api").Info("已清理过期监管事件", "count", res.RowsAffected)
	}
}
