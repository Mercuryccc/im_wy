package main

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"im/server/internal/config"
)

func TestLogSettings(t *testing.T) {
	old := slog.Default()
	defer slog.SetDefault(old)
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2027, 1, 11, 1, 20, 0, 0, time.UTC)
	const zone, plain = "时区是 UTC", "没有设置 IM_HTTPS_ADDR"
	for _, c := range []struct {
		name   string
		cfg    config.Config
		now    time.Time
		server bool
		want   []string
	}{
		{"都设了", config.Config{HTTPSAddr: ":443"}, now.In(loc), true, nil},
		{"都没设", config.Config{HTTPAddr: ":8080"}, now, true, []string{zone, plain}},
		{"im-worker 不提供接口", config.Config{}, now, false, []string{zone}},
		{"接口桩只有 HTTP", config.Config{Stubs: true}, now.In(loc), true, nil},
	} {
		logs := &logBuffer{}
		slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))
		logSettings(c.cfg, c.now, c.server)
		got := logs.String()
		if n := strings.Count(got, `"level":"WARN"`); n != len(c.want) {
			t.Errorf("%s：%d 条警告，应为 %d：%s", c.name, n, len(c.want), got)
		}
		for _, w := range append(c.want, `"now":"`+c.now.Format(time.DateTime)+`"`) {
			if !strings.Contains(got, w) {
				t.Errorf("%s：没有 %s：%s", c.name, w, got)
			}
		}
	}
}
