//go:build system

package adapter

import (
	"testing"

	"hosaka.cc/virga/test/suite"
)

func TestMain(m *testing.M) {
	suite.Main(m, nil)
}
