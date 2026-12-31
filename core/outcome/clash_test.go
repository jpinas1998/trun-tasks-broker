package outcome

import (
	"slices"
	"strings"
	"testing"
)

// 0006, R-7: what each program really writes.
func TestSigns(t *testing.T) {
	for _, c := range []struct {
		output string
		want   []string
	}{
		{"Error: listen EADDRINUSE: address already in use :::3000\n    at Server.setupListenHandle", []string{PortInUse}},
		{"OSError: [Errno 48] Address already in use", []string{PortInUse}},
		{"Error: That port is already in use.", []string{PortInUse}},
		{"\x1b[31mError: http://localhost:4173 is already used, make sure that nothing is running on the port/url\x1b[0m", []string{PortInUse}},
		{"Port 5173 is in use, trying another one...", []string{PortInUse}},
		{"Error: Port 5173 is already in use", []string{PortInUse}},
		{`Got an error creating the test database: database "test_app" already exists`, []string{DatabaseExists}},
		{`django.db.utils.OperationalError: database "test_app" is being accessed by other users` + "\nDETAIL:  There is 1 other session using the database.", []string{DatabaseInUse}},
		{"ERROR 1007 (HY000): Can't create database 'test_app'; database exists", []string{DatabaseExists}},
		{"sqlite3.OperationalError: database is locked", []string{DatabaseLocked}},
		{"SqliteError: SQLITE_BUSY: database is locked\nEADDRINUSE", []string{DatabaseLocked, PortInUse}},
		{strings.Repeat("x", 200_000) + " EADDRINUSE\n", []string{PortInUse}},
		{"3 passed in 0.12s\nthe report is exported\nthe user already exists", nil},
		{"", nil},
	} {
		slices.Sort(c.want)
		if got := Signs(strings.NewReader(c.output)); !slices.Equal(got, c.want) {
			t.Errorf("%.80q: %q, and it should be %q", c.output, got, c.want)
		}
	}
}

// Each sign goes through the hints, also in capitals and with a colour in the middle, and a line that
// has none costs nothing: it is done with the whole output of every job.
func TestHints(t *testing.T) {
	for says, sign := range map[string]string{
		"PORT 80 IS BEING USED": PortInUse, "port is already allocated": PortInUse, "port 80 is taken": PortInUse, "address already in\x1b[0m use": PortInUse,
		"https://x is already used": PortInUse, "3 other sessions using the database": DatabaseInUse, "Database schema is locked": DatabaseLocked, "sqlite_busy": DatabaseLocked,
	} {
		if got := Signs(strings.NewReader("one\n" + says + "\nthree")); !slices.Equal(got, []string{sign}) {
			t.Errorf("%q: %q", says, got)
		}
	}
	plain := strings.Repeat("a line of a test that says NOTHING of a clash\n", 10_000)
	if n := testing.AllocsPerRun(3, func() { Signs(strings.NewReader(plain)) }); n > 20 {
		t.Errorf("%.0f allocations for 10,000 lines that say nothing", n)
	}
}
