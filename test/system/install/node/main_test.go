//go:build system

package node

import (
	"testing"

	"hosaka.cc/virga/test/suite"
)

func TestMain(m *testing.M) {
	suite.Main(m, nil)
}
