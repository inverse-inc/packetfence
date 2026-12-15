package api

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

// The rows of a plugin are deleted in batches, each one its own statement,
// and only its rows. PLUGINS_TEST_DSN is a database with the tables of
// db/pf-schema-X.Y.sql, eg: root@unix(/var/lib/mysql/mysql.sock)/pf
func TestPurgePluginDataBatches(t *testing.T) {
	dsn := os.Getenv("PLUGINS_TEST_DSN")
	if dsn == "" {
		t.Skip("PLUGINS_TEST_DSN is not set")
	}
	database, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	savedTables, savedBudget := pluginStorageTables, pluginPurgeBudget
	defer func() { pluginStorageTables, pluginPurgeBudget = savedTables, savedBudget }()
	for i := range pluginStorageTables {
		pluginStorageTables[i].batch = 3
	}
	count := func(plugin string) [3]int {
		var n [3]int
		for i, table := range []string{"plugin_data", "plugin_search", "plugin_file"} {
			if err := database.QueryRowContext(ctx, "SELECT COUNT(*) FROM `"+table+"` WHERE plugin = ?", plugin).Scan(&n[i]); err != nil {
				t.Fatal(err)
			}
		}
		return n
	}
	fill := func(plugin string, rows int) {
		for i := 0; i < rows; i++ {
			id := fmt.Sprintf("id-%03d", i)
			for _, q := range []string{
				"INSERT INTO plugin_data (plugin, type, id, data) VALUES (?, 't', ?, '{}')",
				"INSERT INTO plugin_search (plugin, type, id, text) VALUES (?, 't', ?, 'some text')",
				"INSERT INTO plugin_file (plugin, type, id, name, size, sha256, content) VALUES (?, 't', ?, 'f', 1, REPEAT('0', 64), 'x')",
			} {
				if _, err := database.ExecContext(ctx, q, plugin, id); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	for _, plugin := range []string{"purge-a", "purge-b", "Purge-A"} {
		for _, table := range []string{"plugin_data", "plugin_search", "plugin_file"} {
			database.ExecContext(ctx, "DELETE FROM `"+table+"` WHERE plugin = ?", plugin)
		}
	}
	fill("purge-a", 10)
	fill("purge-b", 4)

	// no time left after the first batch of a table: not complete, the next
	// call goes on
	pluginPurgeBudget = -time.Second
	deleted, complete, err := purgePluginData(ctx, database, "purge-a")
	if err != nil || complete || deleted["plugin_file"] != 3 {
		t.Fatalf("first call: %v complete %v %v", deleted, complete, err)
	}
	if n := count("purge-a"); n != [3]int{10, 10, 7} {
		t.Errorf("after the first call: %v", n)
	}
	pluginPurgeBudget = time.Minute
	deleted, complete, err = purgePluginData(ctx, database, "purge-a")
	if err != nil || !complete || deleted["plugin_file"] != 7 || deleted["plugin_search"] != 10 || deleted["plugin_data"] != 10 {
		t.Fatalf("second call: %v complete %v %v", deleted, complete, err)
	}
	if n := count("purge-a"); n != [3]int{} {
		t.Errorf("purged: %v left", n)
	}
	if n := count("purge-b"); n != [3]int{4, 4, 4} {
		t.Errorf("the rows of another plugin: %v", n)
	}
	// nothing to erase is complete
	if deleted, complete, err := purgePluginData(ctx, database, "purge-a"); err != nil || !complete || deleted["plugin_data"] != 0 {
		t.Errorf("nothing left: %v complete %v %v", deleted, complete, err)
	}
	purgePluginData(ctx, database, "purge-b")
}
