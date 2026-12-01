package postgres

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/morehao/golib/dbaccess/dbgorm"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

type dialector struct{}

func init() {
	dbgorm.Register("postgres", &dialector{})
}

func (d *dialector) Name() string {
	return "postgres"
}

func (d *dialector) MatchDSN(dsn string) bool {
	lower := strings.ToLower(dsn)
	return strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://")
}

func (d *dialector) Dialector(dsn string) gorm.Dialector {
	return postgres.Open(dsn)
}

func (d *dialector) ParseDSN(dsn string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", fmt.Errorf("parse postgres dsn failed: %w", err)
	}
	db := strings.TrimPrefix(u.Path, "/")
	if db == "" {
		return "", fmt.Errorf("database name is required in postgres dsn")
	}
	return db, nil
}
