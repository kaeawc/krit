package gradlemodelcmd

import (
	"os"
	"testing"
)

// TestMain points GRADLE_USER_HOME at an empty directory, so the inputs the tests list do not depend on the
// machine's Gradle user home.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "gradle-user-home")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("GRADLE_USER_HOME", home); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}
