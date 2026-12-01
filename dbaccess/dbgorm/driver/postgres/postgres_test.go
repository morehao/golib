package postgres

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDialectorName(t *testing.T) {
	d := &dialector{}
	assert.Equal(t, "postgres", d.Name())
}

func TestDialectorMatchDSN(t *testing.T) {
	d := &dialector{}
	assert.True(t, d.MatchDSN("postgres://postgres:123456@127.0.0.1:5432/demo"))
	assert.True(t, d.MatchDSN("postgresql://postgres:123456@127.0.0.1:5432/demo"))
	assert.True(t, d.MatchDSN("POSTGRES://postgres:123456@127.0.0.1:5432/demo"))
	assert.False(t, d.MatchDSN("mysql://root:123456@127.0.0.1:3306/demo"))
}

func TestDialectorParseDSN(t *testing.T) {
	d := &dialector{}
	db, err := d.ParseDSN("postgres://postgres:123456@127.0.0.1:5432/demo?sslmode=disable")
	assert.Nil(t, err)
	assert.Equal(t, "demo", db)

	db, err = d.ParseDSN("postgresql://postgres:123456@127.0.0.1:5432/demo?sslmode=disable")
	assert.Nil(t, err)
	assert.Equal(t, "demo", db)
}
