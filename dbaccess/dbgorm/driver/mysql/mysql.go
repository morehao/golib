package mysql

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/morehao/golib/dbaccess/dbgorm"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

type dialector struct{}

func init() {
	dbgorm.Register("mysql", &dialector{})
}

func (d *dialector) Name() string {
	return "mysql"
}

func (d *dialector) MatchDSN(dsn string) bool {
	return strings.HasPrefix(strings.ToLower(dsn), "mysql://")
}

func (d *dialector) Dialector(dsn string) gorm.Dialector {
	connStr, err := normalizeMySQLURI(dsn)
	if err != nil {
		return mysql.Open(dsn)
	}
	return mysql.Open(connStr)
}

func (d *dialector) ParseDSN(dsn string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", fmt.Errorf("parse mysql dsn failed: %w", err)
	}
	return strings.TrimPrefix(u.Path, "/"), nil
}

func normalizeMySQLURI(uri string) (string, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return "", fmt.Errorf("parse mysql uri failed: %w", err)
	}

	user := u.User.Username()
	pass, _ := u.User.Password()
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "3306"
	}
	db := strings.TrimPrefix(u.Path, "/")

	query := u.RawQuery
	if query != "" {
		query = "?" + query
	}

	return fmt.Sprintf("%s:%s@tcp(%s:%s)/%s%s", user, pass, host, port, db, query), nil
}
