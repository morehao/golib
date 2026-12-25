package gresty

import (
	"context"

	"github.com/morehao/golib/glog"
)

type glogAdapter struct {
	logger glog.Logger
}

func newGlogAdapter(logger glog.Logger) *glogAdapter {
	return &glogAdapter{logger: logger}
}

func (g *glogAdapter) Debugf(format string, v ...any) {
	g.logger.Debugf(context.Background(), format, v...)
}

func (g *glogAdapter) Errorf(format string, v ...any) {
	g.logger.Errorf(context.Background(), format, v...)
}

func (g *glogAdapter) Warnf(format string, v ...any) {
	g.logger.Warnf(context.Background(), format, v...)
}

// Resty 格式化后的诊断信息无法可靠分离 URL，关闭该通道，仍保留结构化请求日志。
type silentRestyLogger struct{}

func (silentRestyLogger) Debugf(string, ...any) {}
func (silentRestyLogger) Warnf(string, ...any)  {}
func (silentRestyLogger) Errorf(string, ...any) {}
