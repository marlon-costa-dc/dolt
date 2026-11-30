// Copyright 2026 Dolthub, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package dtables_test

import (
	"context"
	"fmt"
	"io"
	"testing"

	gms "github.com/dolthub/go-mysql-server"
	"github.com/dolthub/go-mysql-server/sql"
	"github.com/stretchr/testify/require"

	"github.com/dolthub/dolt/go/libraries/doltcore/dtestutils"
	"github.com/dolthub/dolt/go/libraries/doltcore/env"
	"github.com/dolthub/dolt/go/libraries/doltcore/env/actions"
	"github.com/dolthub/dolt/go/libraries/doltcore/sqle"
	"github.com/dolthub/dolt/go/libraries/doltcore/table/editor"
	"github.com/dolthub/dolt/go/libraries/utils/filesys"
	"github.com/dolthub/dolt/go/store/types"
)

func TestDiffTable(t *testing.T) {
	// https://github.com/dolthub/dolt/issues/12139
	t.Run("shallow clone skips ghost commits", func(t *testing.T) {
		ctx := context.Background()
		srcEnv := dtestutils.CreateTestEnv()
		defer srcEnv.Close()

		srcEngine, srcCtx := newTestSQLEngine(t, ctx, srcEnv)
		setupStmts := []string{
			"CREATE TABLE t (pk INT PRIMARY KEY, v VARCHAR(10));",
			"INSERT INTO t VALUES (1, 'a'), (2, 'b');",
			"CALL dolt_commit('-Am', 'c0');",
			"CALL dolt_branch('feat');",
			"CALL dolt_checkout('feat');",
			"UPDATE t SET v = 'b1' WHERE pk = 2;",
			"CALL dolt_commit('-am', 'f1');",
			"UPDATE t SET v = 'b2' WHERE pk = 2;",
			"CALL dolt_commit('-am', 'f2');",
			"CALL dolt_checkout('main');",
			"UPDATE t SET v = 'a1' WHERE pk = 1;",
			"CALL dolt_commit('-am', 'c1');",
			"UPDATE t SET v = 'a2' WHERE pk = 1;",
			"CALL dolt_commit('-am', 'c2');",
			"UPDATE t SET v = 'a3' WHERE pk = 1;",
			"CALL dolt_commit('-am', 'c3');",
			"UPDATE t SET v = 'a4' WHERE pk = 1;",
			"CALL dolt_commit('-am', 'c4');",
			"CALL dolt_merge('--no-ff', 'feat', '-m', 'merge');",
		}
		for _, stmt := range setupStmts {
			mustQueryRows(t, srcCtx, srcEngine, stmt)
		}

		f1Hash := mustQueryString(t, srcCtx, srcEngine, "SELECT hashof('feat~1');")
		f2Hash := mustQueryString(t, srcCtx, srcEngine, "SELECT hashof('feat');")
		c3Hash := mustQueryString(t, srcCtx, srcEngine, "SELECT hashof('main~2');")

		shallowEnv := newShallowCloneEnv(t, ctx, srcEnv, 3)
		defer shallowEnv.Close()

		shallowEngine, shallowCtx := newTestSQLEngine(t, ctx, shallowEnv)

		// Full scan returns all real commit-parent diffs without failing on ghosts.
		fullRows := mustQueryRows(t, shallowCtx, shallowEngine, `SELECT
				(SELECT message FROM dolt_log WHERE commit_hash = to_commit) AS to_c,
				(SELECT message FROM dolt_log WHERE commit_hash = from_commit) AS from_c,
				to_pk, to_v
			FROM dolt_diff_t
			ORDER BY to_c, from_c, to_pk;`)
		require.Equal(t, []sql.Row{
			{"c4", "c3", int32(1), "a4"},
			{"f2", "f1", int32(2), "b2"},
			{"merge", "c4", int32(2), "b2"},
			{"merge", "f2", int32(1), "a4"},
		}, fullRows)

		// A from_commit lookup reaches f2 even though c3's ghost parent has height 0.
		fromRows := mustQueryRows(t, shallowCtx, shallowEngine, fmt.Sprintf(`SELECT
				(SELECT message FROM dolt_log WHERE commit_hash = to_commit) AS to_c,
				(SELECT message FROM dolt_log WHERE commit_hash = from_commit) AS from_c,
				to_pk, to_v
			FROM dolt_diff_t
			WHERE from_commit = '%s'
			ORDER BY to_c, to_pk;`, f1Hash))
		require.Equal(t, []sql.Row{
			{"f2", "f1", int32(2), "b2"},
		}, fromRows)

		// A to_commit lookup skips commits with a ghost parent and keeps real pairs.
		toRows := mustQueryRows(t, shallowCtx, shallowEngine, fmt.Sprintf(`SELECT
				(SELECT message FROM dolt_log WHERE commit_hash = to_commit) AS to_c,
				(SELECT message FROM dolt_log WHERE commit_hash = from_commit) AS from_c,
				to_pk, to_v
			FROM dolt_diff_t
			WHERE to_commit IN ('%s', '%s')
			ORDER BY to_c, to_pk;`, c3Hash, f2Hash))
		require.Equal(t, []sql.Row{
			{"f2", "f1", int32(2), "b2"},
		}, toRows)
	})
}

// newTestSQLEngine creates an engine and context backed by |dEnv|.
func newTestSQLEngine(t *testing.T, ctx context.Context, dEnv *env.DoltEnv) (*gms.Engine, *sql.Context) {
	t.Helper()
	db, err := sqle.NewDatabase(ctx, "dolt", dEnv.DbData(ctx), editor.Options{})
	require.NoError(t, err)
	engine, sqlCtx, err := sqle.NewTestEngine(dEnv, ctx, db)
	require.NoError(t, err)
	return engine, sqlCtx
}

// newShallowCloneEnv clones |srcEnv| at |depth| into a fresh local test repo.
func newShallowCloneEnv(t *testing.T, ctx context.Context, srcEnv *env.DoltEnv, depth int) *env.DoltEnv {
	t.Helper()
	fs, err := filesys.LocalFilesysWithWorkingDir(t.TempDir())
	require.NoError(t, err)
	hdp := func() (string, error) { return fs.TempDir(), nil }
	r := env.NewRemote("origin", "mem://origin", nil)
	dstEnv, err := actions.EnvForClone(ctx, types.Format_DOLT, r, "cloned", fs, "test", hdp)
	require.NoError(t, err)
	err = actions.CloneRemote(ctx, srcEnv.DoltDB(ctx), "origin", "main", false, depth, dstEnv, nil)
	require.NoError(t, err)
	return dstEnv
}

// mustQueryString executes |query| and returns the single string cell.
func mustQueryString(t *testing.T, ctx *sql.Context, engine *gms.Engine, query string) string {
	t.Helper()
	rows := mustQueryRows(t, ctx, engine, query)
	require.Len(t, rows, 1)
	s, ok := rows[0][0].(string)
	require.True(t, ok)
	return s
}

// mustQueryRows executes |query| on |engine| and returns all resulting rows.
func mustQueryRows(t *testing.T, ctx *sql.Context, engine *gms.Engine, query string) []sql.Row {
	t.Helper()
	_, iter, _, err := engine.Query(ctx, query)
	require.NoError(t, err)
	var rows []sql.Row
	for {
		row, err := iter.Next(ctx)
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		rows = append(rows, row)
	}
	require.NoError(t, iter.Close(ctx))
	return rows
}
