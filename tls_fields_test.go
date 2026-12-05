package main

import (
	"strings"
	"testing"

	"github.com/Ben-guanzhi/dbcore/mysql"
	"github.com/Ben-guanzhi/dbcore/postgres"
)

// The certificate fields ride on dbcore.ConnSpec, which already knows how to
// put them in each engine's DSN. This pins that the saved fields reach the
// kernel and come out in the DSN a connection is opened with.
func TestConnectionConfigCertificatesReachTheDSN(t *testing.T) {
	cfg := ConnectionConfig{
		Type: "postgresql", Host: "db", Port: 5432, Username: "u", Password: "p", Database: "app",
		SSLMode: "verify-full", RootCA: "C:/certs/ca.pem", ClientCert: "C:/certs/c.pem", ClientKey: "C:/certs/k.pem",
	}
	spec := connSpec(cfg)
	if spec.RootCert != "C:/certs/ca.pem" || spec.ClientCert != "C:/certs/c.pem" || spec.ClientKey != "C:/certs/k.pem" {
		t.Fatalf("ConnSpec certificates = %q %q %q", spec.RootCert, spec.ClientCert, spec.ClientKey)
	}
	dsn := postgres.DSN(spec)
	for _, want := range []string{"sslmode=verify-full", "sslrootcert=C%3A%2Fcerts%2Fca.pem", "sslcert=C%3A%2Fcerts%2Fc.pem", "sslkey=C%3A%2Fcerts%2Fk.pem"} {
		if !strings.Contains(dsn, want) {
			t.Errorf("PostgreSQL DSN lacks %s: %s", want, dsn)
		}
	}

	// An empty certificate set leaves no trace, so old connections connect as before.
	mysqlDSN := mysql.DSN(connSpec(ConnectionConfig{Type: "mysql", Host: "h", Username: "u", SSLMode: "require"}))
	if !strings.Contains(mysqlDSN, "tls=skip-verify") {
		t.Errorf("MySQL DSN should map require to skip-verify: %s", mysqlDSN)
	}
	if strings.Contains(mysqlDSN, "ssl") {
		t.Errorf("MySQL DSN mentions certificates that were not set: %s", mysqlDSN)
	}
}

func TestCertificateFieldsSurviveSaveAndLoad(t *testing.T) {
	cfg := ConnectionConfig{ID: "c", Name: "n", Type: "postgresql", RootCA: "ca.pem", ClientCert: "c.pem", ClientKey: "k.pem"}
	a := &App{connections: map[string]*Connection{}, savedConnections: []ConnectionConfig{cfg}}
	t.Setenv("TABLEPRO_HOME", t.TempDir())
	a.filePath = connectionsFilePath()
	a.saveToFile()
	loaded, ok, err := readJSONFile[ConnectionConfig](a.filePath)
	if err != nil || !ok || len(loaded) != 1 {
		t.Fatalf("read back: %d loaded, ok=%v, err=%v", len(loaded), ok, err)
	}
	if loaded[0].RootCA != "ca.pem" || loaded[0].ClientCert != "c.pem" || loaded[0].ClientKey != "k.pem" {
		t.Errorf("after round trip: %q %q %q", loaded[0].RootCA, loaded[0].ClientCert, loaded[0].ClientKey)
	}
}
