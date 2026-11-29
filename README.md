# mysqldance

[![main](https://github.com/wtnb75/mysqldance/actions/workflows/main.yml/badge.svg)](https://github.com/wtnb75/mysqldance/actions/workflows/main.yml)

A CLI that connects directly to MySQL and writes databases to a flat directory of SQL files with **one record per line and fully deterministic output**. The same data always produces the same bytes, so you can keep dumps in Git and review diffs, or hand them straight to the official MySQL Docker image's `/docker-entrypoint-initdb.d` to restore.

Targets MySQL 8.0 and later (including 8.4), MariaDB (tested on 10.11 and 11.4; see [MariaDB](#mariadb)), MySQL 5.7 (tested on 5.7.44 only; see [MySQL 5.7](#mysql-57)) and MySQL 5.6 (tested on 5.6.51 only; see [MySQL 5.6](#mysql-56)). MySQL 5.5 and earlier are not supported. [Compatibility](#compatibility) lists which server, output format and restore destination were actually tried.

## Compatibility

Every cell says how far it is backed, not how likely it is to work. A cell is **Tested** only when an automated test or a recorded manual check (design document, section 11) covers it.

| Mark | Meaning |
| --- | --- |
| **Tested** | An integration test or a recorded manual check passes. |
| **Conditional** | It works for what was tried, with a stated condition or a part not tried. |
| **Fails** | A failure was seen on a real server. The note says why. |
| **Unverified** | Not tried. Do not assume it works, or that it fails. |

### Source server and `--target`

The source is the server `mysqldance` reads. The cells say whether the output was produced and restored into a server of that kind (`--target mysql` into the same server, `sqlite` through `modernc.org/sqlite`, `postgres` into PostgreSQL 17) with every row compared afterwards.

| Source | `--target mysql` | `--target sqlite` | `--target postgres` |
| --- | --- | --- | --- |
| MySQL 8.4 | Tested | Tested | Tested (PostgreSQL 14 to 18) |
| MySQL 8.0 | Tested | Tested | Tested |
| MySQL 5.7.44 ([notes](#mysql-57)) | Tested | Tested | Tested |
| MariaDB 10.11 and 11.4 ([notes](#mariadb)) | Tested | Tested | Tested |
| MySQL 5.6.51 ([notes](#mysql-56)) | Tested | Unverified | Unverified: a zero date, common in 5.6, stops it |
| MySQL 5.5 and earlier | Unverified: refused (support is tracked as B-080) | Unverified | Unverified |
| StarRocks 4.1.7 and Apache Doris 4.1.5 | Fails: the session setup stops at `SET SESSION max_sort_length` (unknown variable). Even past it, neither server gives a consistent snapshot: `START TRANSACTION WITH CONSISTENT SNAPSHOT` is accepted but rows added by another connection become visible, and `FLUSH TABLES WITH READ LOCK` is a syntax error (design document, section 11, B-074) | Fails: the same session setup stops it before the writer is chosen | Fails: the same |
| MySQL 9.x and other MySQL-compatible servers (TiDB and so on) | Unverified | Unverified | Unverified |

Notes:

- Only the versions named were run; other releases of the same series are unverified (5.7.21 only for the session settings).
- `--target postgres` stops on a value PostgreSQL cannot hold (a zero date, a NUL byte), whatever the source; zero dates are common in old servers. See [PostgreSQL output](#postgresql-output).
- MySQL 5.6.51 is tested with `--target mysql` only. Its `--target sqlite` and `--target postgres` output was made and compared with 5.7.44's by hand (design document, section 11, B-079), but no test restores it, so those cells stay unverified.

### Output and restore destination

`--target mysql` output (the rows are the source; the columns are the server the files are restored into):

| Output from | into MySQL 5.7.44 | into MySQL 8.0 | into MySQL 8.4 | into MariaDB 10.11 / 11.4 |
| --- | --- | --- | --- | --- |
| MySQL 8.4 | Unverified | Unverified | Tested | Fails: `utf8mb4_0900_ai_ci` does not exist in MariaDB |
| MySQL 8.0 | Unverified | Tested | Unverified | Unverified (same default collation as 8.4) |
| MySQL 5.7.44 | Tested | Unverified | Conditional: zero-date defaults restore only because of the `SET SQL_MODE` in each file's header; 8.0 was not tried | Unverified |
| MySQL 5.6.51 | Unverified | Unverified | Conditional: zero dates and zero-date defaults restore only because of the `SET SQL_MODE` in each file's header; 8.0 was not tried | Tested (10.11; 11.4 not tried) |
| MariaDB 10.11 | Unverified | Unverified | Unverified | Tested into the same version; 11.4 not tried |
| MariaDB 11.4 | Unverified | Unverified | Fails: `utf8mb4_uca1400_ai_ci` does not exist in MySQL | Tested into the same version; 10.11 not tried |

MariaDB and MySQL outputs are not converted for each other (see [MariaDB](#mariadb)).

`--target mysql` output restored into other MySQL-protocol servers:

| Output from | Restored into | Status |
| --- | --- | --- |
| MySQL 8.4 | StarRocks 4.1.7 | Fails: no table is created. `SET FOREIGN_KEY_CHECKS` / `SET UNIQUE_CHECKS`, `ENGINE=InnoDB`, `DEFAULT CHARSET`, a key inside the column list, `FOREIGN KEY`, `CHECK`, generated columns, `CREATE ALGORITHM=... VIEW`, `b'...'` literals and several types (`UNSIGNED`, `BLOB`, `BIT`, `YEAR`, `ENUM`, `SET`, `DATETIME(n)`) are errors (design document, section 11, B-074) |
| MySQL 8.4 | Apache Doris 4.1.5 | Fails: the same constructs are errors (except `DATETIME(n)`, which Doris accepts), and `BINARY`, `VARBINARY` and `DECIMAL(65,30)` cannot be created either. A string longer than its `varchar(n)` is **silently truncated** on insert (design document, section 11, B-074) |

`--target sqlite` and `--target postgres` output:

| Output | Restored into | Status |
| --- | --- | --- |
| `sqlite` | `modernc.org/sqlite` v1.62.0 (SQLite 3.54.1; what the tests use) | Tested |
| `sqlite` | `sqlite3` command 3.46.1 | Tested (from MySQL 8.0 and 8.4) |
| `sqlite` | `sqlite3` command 3.8.2 | Tested (from `sample_main` of MySQL 8.x, recorded by hand) |
| `sqlite` | `sqlite3` command 3.7.16 to 3.8.1 | Unverified (3.7.16 is the minimum by SQLite's release notes) |
| `sqlite` | `sqlite3` command 3.7.9 | Fails: the multi-row `INSERT` is a syntax error |
| `postgres` | PostgreSQL 14, 15, 16, 17, 18 | Tested (from MySQL 8.4; PostgreSQL 17 also from 8.0, 5.7.44 and MariaDB) |
| `postgres` | PostgreSQL 13 and earlier | Unverified |
| `postgres` | CockroachDB v26.4.0 (single node, insecure) | Conditional: restored by hand from MySQL 8.4 with every row compared (design document, section 11, B-071); no automated test yet (B-150). `integer` becomes 64 bits there |
| `postgres` | DuckDB 2.0.0 | Fails: `SET client_encoding`, `interval(3)`, `timestamptz(0)`, an empty `bytea` (`'\x'`) and `ADD CONSTRAINT ... FOREIGN KEY` are errors, and a `bytea` of two bytes or more is **silently restored as different bytes** (`'\x00FF41'` becomes `00 46 46 34 31`). With those removed by hand, every row count and value matched MySQL 8.4 except that `bytea` (design document, section 11, B-072) |
| `sqlite` | DuckDB 2.0.0 | Fails: `PRAGMA foreign_keys`, an inline `FOREIGN KEY ... ON DELETE CASCADE`, `char(10)` and a 4-byte `INTEGER` column (`INT32`) are errors. With those changed by hand, every row count and value matched MySQL 8.4 (design document, section 11, B-072) |
| `sqlite` | libSQL (`sqld` 0.24.33, SQLite 3.47.0, over HTTP `/v2/pipeline`) | Conditional: every file ran unchanged, one file per request in name order, and every row count and value matched the `sqlite3` restore of the same files and MySQL 8.4's row counts (design document, section 11, B-076); restored by hand, no automated test |
| `sqlite` | Cloudflare D1 (local `wrangler` 4.162.0 only; the real service was not tried) | Fails as is: `BEGIN` / `COMMIT` are rejected, and `PRAGMA foreign_keys=OFF` has no effect, so a data file fails on a foreign key when its parent table is loaded later. Restored by hand as one file with `BEGIN`, `COMMIT` and `PRAGMA foreign_keys` removed and `PRAGMA defer_foreign_keys=on` added on top, every row matched (design document, section 11, B-076) |
| `sqlite` / `postgres` | Other SQLite-compatible or PostgreSQL-compatible DBMSs | Unverified |

When the supported servers or restore destinations change, update these tables in the same change.

## Build

```sh
go build ./cmd/mysqldance
```

To build release-style binaries for every supported OS and architecture (linux, darwin and windows on amd64 and arm64) into `dist/`, run `task snapshot` (requires [GoReleaser](https://goreleaser.com)).

Pushing a tag that starts with `v` (for example `v1.0.0`) runs the `tag` workflow, which publishes a GitHub Release with the archives, `checksums.txt` and a changelog, and pushes the container image (below).

### Container image

A multi-architecture image (linux/amd64 and linux/arm64) is published to `ghcr.io/wtnb75/mysqldance`. It is built on `gcr.io/distroless/static:nonroot`, so it has no shell and runs as a non-root user; the entrypoint is `mysqldance`.

| Tag | Content |
| --- | --- |
| `<version>` (for example `1.0.0`) | The release with that tag |
| `latest` | The newest release that is not a prerelease |
| `main` | The latest commit on `main` (unreleased) |

```sh
docker run --rm --add-host=host.docker.internal:host-gateway -e MYSQL_PWD -v ./dump:/dump ghcr.io/wtnb75/mysqldance:latest \
  -h host.docker.internal -u root -o /dump mydb
```

The container runs as a non-root user (uid 65532), so the output directory you mount must be writable by it. Use `--network host` or any address the container can resolve to reach the server. Pushes to other branches build the image and run `--version` in CI but do not publish it.

## Usage

```sh
MYSQL_PWD=secret mysqldance -h 127.0.0.1 -P 3306 -u root -o ./dump mydb otherdb
```

Put flags **before** the database names (Go's standard `flag` package stops parsing at the first positional argument).

The first argument may name a subcommand. It counts only when it is exactly the name of one (`scan-k`, see "Measuring k-anonymity"; `scan`, see "Scanning for sensitive values"); anything else is the dump above. A database that has the name of a subcommand is dumped by writing the flags first: `mysqldance -o out scan-k` dumps the database `scan-k`.

| Flag | Default | Description |
| --- | --- | --- |
| `-h`, `--host` | `127.0.0.1` | Host to connect to |
| `-P`, `--port` | `3306` | Port to connect to |
| `-u`, `--user` | (none) | User name |
| `--socket` | (none) | Unix socket. Takes precedence over host and port |
| `--password-file` | (none) | File containing the password. One trailing newline is stripped. A warning is logged if group or others can read it |
| `--ssl-mode` | `preferred` | TLS mode: `disabled`, `preferred`, `required`, `verify-ca` or `verify-identity` (see "TLS" below) |
| `--ssl-ca` | (none) | PEM file of CA certificates used to verify the server. Only with `required`, `verify-ca` or `verify-identity`; required by `verify-ca` |
| `-o`, `--output` | (required) | Output directory. Created if missing |
| `--target` | `mysql` | The DBMS the files are written for: `mysql`, `sqlite` or `postgres` (see "SQLite output" and "PostgreSQL output" below). Any other value is a usage error |
| `--definer` | `strip` | `strip` or `keep`: what to do with the `DEFINER=...` clause of views, triggers, stored routines and events. `strip` does not write it, so the objects are created as the user who restores the dump and the name of the dumping user stays out of the output. `keep` writes the clause as `SHOW CREATE` returned it: the restore then needs that user to exist on the target (without it, `CREATE` fails with `ERROR 1449`), and the event of a definer keeps running with the privileges of that user. The output is deterministic either way. With `--target sqlite` or `postgres` it does nothing, as those targets write no routines, triggers or events and drop the clause from views. Any other value is a usage error |
| `--sql-security` | `keep` | `keep` or `invoker`: what to do with `SQL SECURITY` of views and stored routines. `keep` writes it as `SHOW CREATE` returned it. `invoker` makes every view and routine `SQL SECURITY INVOKER`: a view's `SQL SECURITY DEFINER` is replaced, and a routine (which `SHOW CREATE` writes without `SQL SECURITY` when it is `DEFINER`) gets a `SQL SECURITY INVOKER` line after its signature line; one that is `INVOKER` already is not changed. Use it with `--definer=strip`: a `DEFINER` view or routine then runs with the privileges of whoever restores the dump, often an administrator, which is more than its definer had. **It changes the meaning of the objects**: a view shows what the user who queries it may see, not what its definer may, and a routine can do only what its caller may do, so a caller without the privileges on the tables it reads gets an error or fewer rows. The output is deterministic either way. With `--target sqlite` or `postgres` it does nothing (no routines are written, and views lose `SQL SECURITY`). Any other value is a usage error |
| `--pg-schema` | (none) | With `--target postgres`, the schema a database becomes: `DB=SCHEMA`, repeated for each database to rename. Without it a database becomes the schema of its own name, which PostgreSQL refuses for a name starting with `pg_` (see "PostgreSQL output"). `DB` must be a database being dumped and be given once; `SCHEMA` is at most 63 bytes, does not start with `pg_`, is not `information_schema`, and may not equal the schema name of another database of the run. Any other use is a usage error: another `--target`, a malformed value, a database that is not dumped |
| `--case-safe-names` | off | Also escape the ASCII upper-case letters of database and table names in file names as `%XX` (`Users` → `%55sers`), so names that differ only in case, such as `Users` and `users`, get different files instead of failing the run (see "File name escaping"). Off, no file name changes. With it, a name with an upper-case letter gets a different file name, so switching the flag renames those files (the files of the other form are removed as stale) |
| `--rows-per-insert` | `1000` | Average number of rows per `INSERT` statement |
| `--max-insert-bytes` | `1048576` | Upper bound on the size of one `INSERT` statement, in bytes. The statement is split right after the row that exceeds it |
| `--rows-per-file` | `0` | Average number of rows per data file. A table with more rows is split into several files (see "Splitting large tables" below). `0` never splits |
| `--file-mode` | (umask) | Exact octal permission of the output files, e.g. `0640`. The owner must have read permission. By default files get `0666` filtered by the umask |
| `--dir-mode` | (umask) | Exact octal permission of the output directory, e.g. `0750`, applied only when mysqldance creates it (parent directories it creates get `0755` filtered by the umask). The owner must have `rwx`. An existing directory is never changed. By default `0755` filtered by the umask |
| `--exclude-table` | (none) | Leave a table out of the output: no schema, no data file and no triggers. Written `DB.TABLE`, split at the first dot (a database whose name contains a dot cannot be named), with exact names and no wildcards; it may be repeated. The name is compared as the server compares table names, so `lower_case_table_names` decides the case. It must be a base table of a database being dumped: a table that does not exist, a table of a database that is not dumped, and a view are errors (a malformed `DB.TABLE` is a usage error), reported before the output directory is touched. Views that read the table and foreign keys that reference it are still output, with a warning (see "Excluding tables" below) |
| `--no-lock` | off | Do not take the global read lock when a table is not InnoDB; warn instead (see "Non-InnoDB tables and the read lock" below) |
| `--lock-timeout` | `30s` | How long `FLUSH TABLES WITH READ LOCK` may wait for the lock, as a duration (`30s`, `2m`; rounded up to whole seconds). When it has not got the lock by then, the run fails and nothing is written. `0` sets no limit of its own: the server's `lock_wait_timeout` applies (see "Non-InnoDB tables and the read lock" below) |
| `--connect-timeout` | `30s` | How long to wait for each connection to the server to be made (the TCP connect, the server's greeting and the login), as a duration. It applies to the first connection and to every extra one `--jobs` opens. When it runs out, the run fails before anything is written. `0` sets no limit of its own (the TCP connect is then left to the operating system) |
| `--progress` | `auto` | How the progress is shown while the tables are read (see "Progress"): `bar` draws one line on standard error, `log` logs `dump progress` records, `none` shows neither, `auto` is `bar` when standard error is a terminal and `log` otherwise. Any other value is a usage error. It never changes the output files |
| `--progress-interval` | `10s` | How often the run logs a `dump progress` record while it reads the tables (see "Progress"), as a duration such as `30s` or `1m`. `0` logs none. It applies to `--progress log` only: the bar is drawn every 250 ms whatever the value. A negative or unreadable value is a usage error. It never changes the output files |
| `--read-timeout` | `0` | How long to wait for each response from the server, as a duration. A server that stops answering then fails the run instead of stalling it (the driver logs `i/o timeout` as a `WARN` record, with the message `mysql driver` and the driver's text in the attribute `message`, so `--log-format` and `--log-level` apply to it; a connection error from any read from the server, at the start or later, also says the server "may not have answered within the read timeout". The driver cannot tell a timeout from a connection the server dropped, hence "may"). `0` sets no limit, so that a normal read of a large table is never cut off. It is a limit on one wait, not on the whole transfer, but it also covers a statement that sends nothing until it is done: a sort of a large table, and the wait for `FLUSH TABLES WITH READ LOCK`. A value below `--lock-timeout` therefore ends that wait first, so keep it well above both |
| `--sort-memory` | `64MiB` | About how much memory a table without a primary key or NOT NULL unique key (or whose key a masking rule transforms, see "Determinism and ordering") may use while its rows are sorted, from `1MiB` up (`64MiB`, `1GiB`, or a plain number of bytes). Past that, the sorted batches go to temporary files in the output directory and are merged (see "Limitations"). With `--jobs N`, N tables are sorted at once, so the total is up to N times this |
| `--mask-rules` | (none) | A YAML file of rules that transform column values as the rows are read, so that the output holds only the transformed rows (see "Masking rows" below). The file is read and checked before the connection is opened, and the rules are checked against the databases before the output directory is touched. A file that cannot be read, a rule that is wrong and a rule for a column that does not exist are errors, and every problem found is reported at once |
| `--strict-rules` | off | Exits with code 1, once the dump is complete and in place, when a masking rule was applied to no value in any row of a table that has rows (a misspelled path, or a column that is NULL in every row). The rows each rule was applied to are logged either way. It needs `--mask-rules` (alone it is a usage error). See "Masking rows" |
| `--strict-columns` | off | Makes an output column that has no rule (and no `DB.TABLE.*` rule of `keep` for its table) an error, so that a new column cannot reach a dump without someone deciding on it; `use: keep` records "no masking needed". It needs `--mask-rules` (alone it is a usage error). See "Masking rows" |
| `--salt-file` | (none) | A file that holds the salt for the transforms that need one; the environment variable `MYSQLDANCE_SALT` is used when the flag is not given, and the file wins when both are. The salt is at least 16 bytes (one trailing newline is cut off the file), and a file that group or others can read or write is refused. There is no default salt, and no flag takes the value itself (it would show in the process list). It needs `--mask-rules` (alone it is a usage error). A salt that is given is always checked, even when no rule uses it (`fixed`, `nullify` and `keep` do not); `MYSQLDANCE_SALT` is ignored when there are no rules. No message shows the salt |
| `-j`, `--jobs` | `1` | Number of tables read in parallel, each on a connection of its own, from 1 to 64. The default `1` reads everything on one connection, as before, and needs no `RELOAD` privilege. Above `1` the global read lock is always taken, so the account needs `RELOAD` (`FLUSH_TABLES` also works on MySQL 8.0 and later), and `--no-lock` cannot be combined with it (see "Parallel reads" below) |
| `--git-commit` | off | After the dump is in place, records it as the day's generation: a commit on the branch `daily/YYYY-MM-DD` (UTC) of the git repository in the output directory, which is made if missing. The output directory must be the top of a repository of its own. See "Git generations" |
| `--git-message` | `mysqldance: dump DB...` | The commit message of the generation. It needs `--git-commit` (alone it is a usage error) |
| `--git-push` | off | Pushes the generation branches the remote lacks. It needs `--git-commit` (alone it is a usage error) |
| `--git-remote` | `origin` | The remote `--git-push` sends to. It needs `--git-push` (alone it is a usage error) |
| `--log-level` | `info` | Lowest level of the log records written to standard error: `debug`, `info`, `warn` or `error`. Warnings are `warn` records, so `error` hides them (see "Warnings" below) |
| `--log-format` | `text` | Format of the log records: `text` (`key=value`, as `log/slog`'s text handler writes it) or `json` (one JSON object per line). The error that ends a failed run is an `ERROR` record too (`msg="dump failed"`, the message in the `error` attribute), so it follows both flags; the exit code is 1 and nothing goes to standard output. A mistake in the flags themselves is still printed as a plain `mysqldance: ...` line |
| `--version` | off | Print the version and commit to standard output, then exit with 0. Builds made without the release ldflags use the build info Go recorded: the module version for `go install ...@vX.Y.Z`, and the VCS revision (with `-dirty` for a modified tree) for `go build` in a checkout. Without VCS information they print `dev` and `unknown` |
| positional | (at least one required) | Names of the databases to dump |

- The password is never accepted on the command line. If `--password-file` is given its contents are used; otherwise the `MYSQL_PWD` environment variable is used.
- Prefer `--password-file` for anything but a throwaway run. On some systems the environment of a process can be read by other processes of the same host (for example through `/proc/<pid>/environ` or `ps e`), and it is inherited by every child process of the shell that exported it. A password file is not, and mysqldance warns when one is readable by group or others (see "Warnings").
- The exit code is 0 on success and 1 on any error (including usage errors). Errors and warnings go to standard error.
- Naming a system database (`information_schema`, `mysql`, `performance_schema`, `sys`) or a database that does not exist is an error. Every name is checked right after connecting, before the output directory is touched and before any lock is taken, so one bad name among several stops the run with nothing created, written or deleted.

### TLS

The dump can contain personal data, and the password exchange and every row travel over the connection, so use TLS for any server that is not on the same host. The modes are modeled on the `mysql` client's `--ssl-mode` (values are lowercase, with hyphens):

| `--ssl-mode` | Behavior |
| --- | --- |
| `disabled` | Never use TLS |
| `preferred` (default) | Use TLS if the server supports it, otherwise fall back to clear text. The certificate is not verified, so this protects against eavesdropping only |
| `required` | Use TLS; fail if the server does not support it. The certificate is not verified unless `--ssl-ca` is given, in which case its chain is checked against that CA |
| `verify-ca` | Like `required`, and always verify the certificate chain against the CAs in `--ssl-ca` (required). The host name is not checked |
| `verify-identity` | Verify the certificate chain and that the certificate matches `--host`. Uses `--ssl-ca` if given, otherwise the system CAs. Cannot be combined with `--socket` |

- Before this option existed, connections were always clear text. The default `preferred` encrypts when the server allows it; use `--ssl-mode disabled` to get the old behavior.
- Only `preferred` can fall back to clear text. A server that does not support TLS makes every stricter mode fail before credentials are sent.
- Over a Unix socket (`--socket`), `preferred` does not use TLS, as in the `mysql` client. The other modes still apply.
- `verify-identity` uses Go's host name check, which needs the server certificate to carry a Subject Alternative Name matching `--host`; a certificate with only a Common Name is rejected.
- `--ssl-ca` with `disabled` or `preferred` is a usage error, because the file would be ignored. Client certificates are not supported.

### Restoring with Docker

```sh
docker run -d -e MYSQL_ROOT_PASSWORD=root -v ./dump:/docker-entrypoint-initdb.d mysql:8.4
```

In essence this is `docker run -v ./dump:/docker-entrypoint-initdb.d mysql` (the official image refuses to start without something like `MYSQL_ROOT_PASSWORD`, hence the extra flag above). On first start the entrypoint feeds the `*.sql` files in lexicographic file name order, restoring the databases. When loading by hand with the `mysql` client, also run the files one at a time in lexicographic file name order.

## Output format

The output directory is flat (no subdirectories). For each database, these files are written:

| File | Content |
| --- | --- |
| `<db>.00-schema.sql` | The fixed header (with `CREATE DATABASE IF NOT EXISTS` between the `SET` statements and `USE`), then `DROP TABLE IF EXISTS` and `CREATE TABLE` for each table (by name). The views are not here (see `17-views`) |
| `<db>.10-data.<table>.sql` | The fixed header, then the table's `INSERT` statements |
| `<db>.15-routines.sql` | Only for a database that has stored procedures or functions (see "Stored routines"): the fixed header, then `DROP PROCEDURE` / `DROP FUNCTION IF EXISTS`, `SET SQL_MODE` and `CREATE` for each routine |
| `<db>.17-views.sql` | Only for a database that has views (see "Views"): the fixed header, then `DROP VIEW IF EXISTS` and `CREATE VIEW` for each view, in dependency order |
| `<db>.20-triggers.sql` | Only for a database that has triggers (see "Triggers"): the fixed header, then `DROP TRIGGER IF EXISTS`, `SET SQL_MODE` and `CREATE TRIGGER` for each trigger |
| `<db>.25-events.sql` | Only for a database that has events (see "Events"): the fixed header, then `DROP EVENT IF EXISTS`, `SET SQL_MODE`, `SET TIME_ZONE` and `CREATE EVENT` for each event |

Every file starts with the same fixed header. In the schema file, `CREATE DATABASE IF NOT EXISTS ...;` goes between the `SET` statements and `USE` (`SET NAMES utf8mb4` runs first so that non-ASCII database names are read correctly even when the client's default character set is not `utf8mb4`).

```sql
SET NAMES utf8mb4;
SET TIME_ZONE='+00:00';
SET SQL_MODE='NO_AUTO_VALUE_ON_ZERO';
SET FOREIGN_KEY_CHECKS=0;
SET UNIQUE_CHECKS=0;
USE `<db>`;
```

A data file has ``INSERT INTO `t` VALUES`` followed by the values, one record per line. Generated columns are not written, and column names are listed explicitly (``INSERT INTO `t` (`c1`, ...) VALUES``) only for tables that have a generated or `INVISIBLE` column. A table with zero rows produces a file containing only the header.

### Views

A database with views gets `<db>.17-views.sql` (a database without any gets no such file, and one left from an earlier dump is removed). The name sorts after every data file and after `<db>.15-routines.sql`, and before `<db>.20-triggers.sql`: MySQL checks a view's body when it runs `CREATE VIEW`, so a view that calls a stored function restores only once the function exists (`ERROR 1305 (42000): FUNCTION db.f does not exist` otherwise). The views are in dependency order, as before; the `DEFINER=...` clause is not written. `SQL SECURITY` is written as the server returned it, unless `--sql-security=invoker` makes it `INVOKER`. This applies to `--target mysql` only: the SQLite and PostgreSQL outputs keep their views in the schema file.

**Dumps made before this layout** have the views in `<db>.00-schema.sql`. The next dump into the same directory moves them to `<db>.17-views.sql`, so that one diff is large: every `CREATE VIEW` leaves the schema file and appears in the new one.

### Stored routines

A database with stored procedures or functions also gets `<db>.15-routines.sql` (a database without any gets no such file, and one left from an earlier dump is removed). The name sorts after every data file and before `<db>.17-views.sql` and `<db>.20-triggers.sql`, because a view or a trigger may call a routine.

- Each routine is written as `DROP PROCEDURE IF EXISTS` (or `DROP FUNCTION IF EXISTS`), `SET SQL_MODE='...'` and the statement of `SHOW CREATE PROCEDURE` / `SHOW CREATE FUNCTION`. The `sql_mode` is the one the routine was created under, because it changes how the body is parsed.
- **The `DEFINER=...` clause is not written**, as for views and triggers: the routines are created as the user who restores the dump. A routine with `SQL SECURITY DEFINER` (the default) then runs with the privileges of that user. `--definer=keep` writes the clause; the user must exist when the dump is restored. `--sql-security=invoker` adds `SQL SECURITY INVOKER` after the signature line, so the routine runs with the privileges of its caller (a routine that is `INVOKER` already is not changed).
- Bodies contain `;`, so the statements end with a delimiter set by `DELIMITER`, chosen and restored exactly as for triggers (see "Triggers"): the file restores with the `mysql` client, which is what `docker-entrypoint-initdb.d` runs. A routine with a line that starts with `DELIMITER` fails the run.
- Procedures come first, then functions, each by name in byte order. A routine does not depend on another at creation time (the server does not look up what a body calls), so the order only keeps the output the same every run.
- The character set, collation and database collation recorded with a routine are not kept: the file runs with `SET NAMES utf8mb4`, and a string parameter without its own character set takes the default of the restored database.
- A routine whose statement the server lists but returns as `NULL` (the account lacks `SHOW_ROUTINE`, or `EXECUTE` / `ALTER ROUTINE` on it) is an error, not a silent omission. A routine the server does not list at all for lack of privileges is not seen, and nothing else tells that it exists, so the run reads the account's `SHOW GRANTS` first and fails, before the output directory is touched, when none of `SHOW_ROUTINE`, `CREATE ROUTINE`, `ALTER ROUTINE` or `EXECUTE` is held on `*.*` or on the database (see "Privileges for listing objects" below). `EXECUTE` and `ALTER ROUTINE` list a routine but do not let the account read another account's routine body on MySQL 8.x; that is the `NULL` error above, and `SHOW_ROUTINE` is what fixes it.
- Restoring needs the right to create them. With binary logging on (the MySQL 8 default), a function that is not declared `DETERMINISTIC`, `NO SQL` or `READS SQL DATA` fails with error 1418 unless the restoring user has `SUPER` or `log_bin_trust_function_creators` is `1` (MySQL's documented rule for stored functions; not tried here).
- `--target sqlite` and `--target postgres` do not write routines (their bodies are MySQL syntax); a warning names each one.
- Verified by restoring and comparing the definitions on MySQL 8.0 and 8.4 only; MySQL 5.7, 5.6 and MariaDB are not tried for routines.

### Triggers

A database with triggers also gets `<db>.20-triggers.sql` (a database without any gets no such file, and one left from an earlier dump is removed). The name sorts after every data file, so the triggers are created once all rows are in and loading fires none of them; it sorts before `<db>.90-constraints.sql`.

- Each trigger is written as `DROP TRIGGER IF EXISTS`, `SET SQL_MODE='...'` and the statement of `SHOW CREATE TRIGGER`. The `sql_mode` is the one the trigger was created under, because it changes how the body is parsed (`ANSI_QUOTES`, for one).
- **The `DEFINER=...` clause is not written**, as for views: the triggers are created as the user who restores the dump, and the name of the dumping user stays out of the output. `--definer=keep` writes the clause; the user must exist when the dump is restored.
- **The database name is not written** in the heading: `CREATE TRIGGER db.trg ... ON db.t` becomes `CREATE TRIGGER trg ... ON t`, so the trigger is created in whichever database the file restores into. A database name inside the body (`INSERT INTO db.log ...`) is not rewritten: such a trigger still writes to the old database after a restore under another name (backlog B-154). MariaDB and MySQL 5.7 return the statement as it was written, so a trigger created with the database name would carry it. Only the heading up to `FOR EACH ROW` is read, and the body is not changed. A heading that cannot be read (for example `IF NOT EXISTS` or `OR REPLACE`), or one that names another database than the one dumped, is an error, not a silent omission.
- Bodies may contain `;`, so the statements end with a delimiter set by `DELIMITER` (`$$`; if a statement contains it, or ends with a character that would join it, the next of `//`, `##`, `%%`, `!!`, `$$$` and so on). A trigger with a line that starts with `DELIMITER` fails the run, because the client would run that line as a command. `DELIMITER` is a command of the `mysql` client: the file restores with the client (which is what `docker-entrypoint-initdb.d` runs), not through a driver that sends the whole file as one multi-statement query.
- Triggers are ordered by table, timing (`AFTER` before `BEFORE`) and event, then in the order the server runs them (their creation order), then by name. Triggers of the same table, timing and event are therefore created in the order they run in, so the restored ones run in that order too.
- The character set and collation of the connection the trigger was created with are not kept: the file runs with `SET NAMES utf8mb4`.
- A trigger whose statement cannot be read (the account lacks the `TRIGGER` privilege) is an error, not a silent omission. Without `TRIGGER` the server does not even list the triggers, so the run also fails, before the output directory is touched, when `SHOW GRANTS` shows no `TRIGGER` on `*.*` or on the database (see "Privileges for listing objects" below).
- `--target sqlite` and `--target postgres` do not write triggers (their bodies are MySQL syntax); a warning names each one.

### Events

A database with events also gets `<db>.25-events.sql` (a database without any gets no such file, and one left from an earlier dump is removed). The name sorts after every data file, the routines file and the triggers file, because an event body may call a routine or fire a trigger, and before `<db>.90-constraints.sql`.

- Each event is written as `DROP EVENT IF EXISTS`, `SET SQL_MODE='...'`, `SET TIME_ZONE='...'` and the statement of `SHOW CREATE EVENT`. The `sql_mode` and the time zone are the ones the event was created under: the mode changes how the body is parsed, and the server keeps the session's time zone with the event, so its schedule (`AT`, `STARTS`, `ENDS`) is read in that zone and its body runs in it. The zone is written as the server reports it (`SYSTEM`, an offset such as `+09:00`, or a name such as `Asia/Tokyo`); a name needs the time zone tables loaded in the server that restores the dump.
- **An event keeps the status it has** (`ENABLE`, `DISABLE` or `DISABLE ON SLAVE`). An enabled event is therefore live as soon as the restored server's event scheduler is on, which it is by default in MySQL 8 and so also while `docker-entrypoint-initdb.d` restores: one whose schedule is already due can run during the restore itself, or right after it. To restore without running any event, turn the scheduler off on the restoring server (`event_scheduler=OFF`, for instance `docker run ... mysql --event-scheduler=OFF`) and turn it on when the restore is done. Events are never altered by the dump to avoid this, so the restored definitions equal the source's.
- A one-time event (`AT`) whose time is already past when it is restored is not kept as it was: the server drops it when it is `ON COMPLETION NOT PRESERVE`, and disables it (with a warning) when it is `PRESERVE`. This is the server's rule, not a choice of the dump.
- **The `DEFINER=...` clause is not written**, as for views, triggers and routines: the events are created, and run, as the user who restores the dump. That user needs the `EVENT` privilege on the database. An event has no `SQL SECURITY` clause and always runs with its definer's privileges, so restoring as an administrator makes every event run with those privileges, which can be more than the source's definer had. To avoid that, use `--definer=keep` (the definer's user must exist on the target) or restore with `event_scheduler=OFF`.
- Bodies may contain `;`, so the statements end with a delimiter set by `DELIMITER`, chosen and restored exactly as for triggers (see "Triggers"): the file restores with the `mysql` client. An event with a line that starts with `DELIMITER` fails the run.
- Events are ordered by name in byte order. They do not depend on each other, so the order only keeps the output the same every run.
- The character set and collation of the connection the event was created with are not kept: the file runs with `SET NAMES utf8mb4`.
- An event whose statement the server lists but returns as `NULL` is an error, not a silent omission. An event the server does not list at all for lack of the `EVENT` privilege is not seen, so the run fails, before the output directory is touched, when `SHOW GRANTS` shows no `EVENT` on `*.*` or on the database (see "Privileges for listing objects" below).
- `--target sqlite` and `--target postgres` do not write events (their bodies are MySQL syntax); a warning names each one.
- Verified by restoring and comparing the definitions on MySQL 8.0 and 8.4 only; MySQL 5.7, 5.6 and MariaDB are not tried for events.

### Privileges for listing objects

With only `SELECT`, the server lists no trigger, routine or event of the database and reports no error (`information_schema.TRIGGERS`, `ROUTINES` and `EVENTS` show only what the account may see), so a dump would drop them silently, and delete their files from the last run as stale. Nothing else tells whether a hidden object exists, so the dump checks the account's privileges instead, before the output directory is touched, and **fails when a privilege is missing, even if the database has no such object**:

| Objects | Needs, on `*.*` or on the database (any one of) |
| --- | --- |
| Triggers | `TRIGGER` |
| Routines | `SHOW_ROUTINE` (8.0.20 and later), `CREATE ROUTINE`, `ALTER ROUTINE`, `EXECUTE`; on MySQL 5.7 and MariaDB also `SELECT` on `mysql.proc` |
| Events | `EVENT` |

`ALL PRIVILEGES` covers all of them. Only `SHOW_ROUTINE` (8.x) or `SELECT` on `mysql.proc` (5.7, MariaDB) also lets the account read the body of a routine it did not create; with the others the routine is listed but its statement is `NULL`, which is the error described under "Stored routines". The rows of `SHOW GRANTS FOR CURRENT_USER()` are read for the privilege names only. The check is skipped, and the dump goes on with a warning, when the privileges cannot be told: `SHOW GRANTS` is refused by the server or has a row this does not understand, or the account has a role (its `SHOW GRANTS` has a `GRANT role TO account` row). A broken connection or a timeout in `SHOW GRANTS` is an error of the run, not a skip. On MySQL 5.7 and MariaDB, `SELECT` on `*.*` (or on `mysql.*`) includes `SELECT` on `mysql.proc`, so a read-only account with a global `SELECT` passes for routines. Privileges on a single table or routine do not count, since they do not show every object, so an account that holds only those is refused. The check applies to every `--target`, also to `sqlite` and `postgres`, which write none of these objects: the server hides them from the listing that warns about each skipped one. It was run against MySQL 8.0, 8.4, 5.7.44 and 5.6.51, and MariaDB 10.11 and 11.4.

### SQLite output

`--target sqlite` writes the same files (same names, same one-record-per-line `INSERT`s, same splitting and determinism) in SQL that SQLite runs. The files of one MySQL database restore into one SQLite database; run them in lexicographic file name order:

```sh
LC_ALL=C cat dump/mydb.*.sql | sqlite3 mydb.db
```

- The schema file has no `CREATE DATABASE`, `USE` or `SET`: it starts with `PRAGMA foreign_keys=OFF;`, then one `CREATE TABLE` per table (by name), each followed by its `CREATE [UNIQUE] INDEX` statements. The table definitions are built from `information_schema`, not from `SHOW CREATE TABLE`. A data file runs in one transaction (`PRAGMA foreign_keys=OFF; BEGIN; ... COMMIT;`).
- Column types keep every value exact, except `-0` (reported). Integer types, `YEAR` and `BIT(n)` with `n` up to 63 become `INTEGER`; `FLOAT` and `DOUBLE` become `REAL` (every other value comes back with the same bits, a `FLOAT` as a `double`, but a `-0` comes back as `+0`: SQLite stores a whole-number value of a `REAL` column as an integer, which drops the sign, so no spelling of the literal keeps it. For the values of rows, a warning with the `table` attribute says how many `-0` each column held, once per column: ``column `d` holds 3 values of -0, which SQLite stores as 0 (a REAL column drops the sign of -0)``; a `DEFAULT -0` is not reported); binary and spatial types become `BLOB`. `DECIMAL`, `BIGINT UNSIGNED` and `BIT(64)` become `TEXT`, because SQLite would store a number above 2^63-1 or a decimal as a lossy `REAL`; their values are written as strings. All other types (strings, `ENUM`, `SET`, `JSON`, dates and times) become `TEXT`. `NOT NULL`, the primary key, foreign keys (with `ON DELETE` / `ON UPDATE`), `UNIQUE` keys and ordinary indexes (with `DESC`) are carried over, and so are literal defaults and `DEFAULT CURRENT_TIMESTAMP`.
- **A foreign key whose referenced columns are not a key is not output.** InnoDB accepts any index on the referenced columns, but SQLite needs them to be exactly the parent's primary key or a unique index (in any column order); otherwise writing to the child table fails with `foreign key mismatch` once foreign keys are turned on. Such a foreign key is **not output**, with a warning that names it and the parent table. A foreign key whose parent table is not output (left out with `--exclude-table`) is not output either, with a warning (`foreign key ... references table ..., which is not output`), because writing to the child would fail with `no such table` once foreign keys are turned on. A foreign key into another database is not output either.
- Index names are made unique in the database as `<table>__<index>`; if that collides with another table or index name, the run fails.
- A line break inside a string value is written as `'a'||char(10)||'b'`, so one record stays on one line.
- The files need `sqlite3` 3.7.16 or newer: they use multi-row `VALUES` (3.7.11) and `char()` (3.7.16), according to SQLite's release notes. The restore is verified with `sqlite3` 3.46.1 and 3.8.2 only; 3.7.9 rejects the `INSERT`s, and 3.7.16 to 3.8.1 were not run. See [Compatibility](#compatibility).
- MySQL's `AUTO_INCREMENT` is not carried over (as in the MySQL output, the counter is not restored). Table and column comments, character sets and collations are dropped; text compares as plain bytes in SQLite, which is never stricter than MySQL's collations, so the data always loads.
- **Not output, with a warning for each** (a `WARN` record on standard error with the attribute `database=db`, see "Warnings"; the dump continues): generated columns (their values are not dumped either), `ON UPDATE CURRENT_TIMESTAMP`, default expressions other than `CURRENT_TIMESTAMP`, `FULLTEXT` and `SPATIAL` indexes, indexes with an expression key part or on a generated column, CHECK constraints, foreign keys into another database or onto a table that is not output, and the views that cannot be converted (below). A prefix index (`col(10)`) is created on the whole column, which is also reported. Triggers, stored routines and events are not output either, with a warning for each (their bodies are MySQL syntax).
- **Views are converted by an allow list.** A view's `SELECT` is MySQL syntax, so it is carried over only if every word in it is known to mean the same in SQLite. The `ALGORITHM`, `DEFINER` and `SQL SECURITY` clauses and the character set introducers (`_utf8mb4'x'`) are dropped. Columns, `JOIN` (`INNER`, `LEFT`, `CROSS`), `WHERE`, `GROUP BY`, `HAVING`, `ORDER BY`, `LIMIT`, `UNION`, subqueries, `CASE`, `IN`, `LIKE`, `BETWEEN`, and the functions `COUNT`, `SUM`, `MIN`, `MAX`, `AVG`, `COALESCE`, `IFNULL`, `NULLIF`, `ABS`, `ROUND`, `UPPER`, `LOWER`, `SUBSTR`, `TRIM` and `REPLACE` pass as they are; `IF(a,b,c)` becomes `CASE WHEN a THEN b ELSE c END` and `CONCAT(a,b)` becomes `(a || b)` (an argument that is more than a name or a call is parenthesized). `COUNT(DISTINCT a, b)` is not output, as SQLite takes one expression there. The views are written after the tables, in dependency order. A view with anything else (another function such as `DATE_FORMAT()` or `NOW()`, `WITH CHECK OPTION`, an operator such as `<=>`, a window function, a read of another database) is **not output**, with a warning that names the reason; so is a view that reads a view that is not output. A view that is output but contains something whose result can differ from MySQL (a string literal, `LIKE`, `GROUP BY`, `ORDER BY`, `DISTINCT`, `UNION`, `/`, `%`, `SUM()`, `AVG()`, `ROUND()`, `UPPER()`, `LOWER()`, `SUBSTR()`) gets a warning that says so: SQLite compares and sorts text byte by byte (MySQL's collations are usually case-insensitive) and divides two integers as integers. Two more cautions use the type and the collation of the columns the view reads (the table definitions of the same database): a `DECIMAL`, `BIGINT UNSIGNED` or `BIT(64)` column is `TEXT` in SQLite, so a view that compares it (`=` `<` `>` `<=` `>=` `<>` `!=`), calculates with it (`+` `-` `*` `/` `%`), uses it in `BETWEEN`, or passes it as the argument of `SUM()`, `AVG()`, `MIN()`, `MAX()`, `ROUND()` or `ABS()` gets the warning `a numeric column held as TEXT`, as that is done as text; and a text column (`CHAR`, `VARCHAR`, the `TEXT` types, `ENUM`, `SET`) whose collation ends in `_ci` gets `a case-insensitive text column` when it is compared with another text column (also in `JOIN ... ON`) or is the argument of `MIN()` or `MAX()` (a comparison with a literal is the string literal caution above). **These two look only at a column written `alias.column` that belongs to a base table of the same database.** A column of a derived table (`FROM (SELECT ...) x`) or of another view, a column that cannot be found, and an alias used for two tables are not looked at, and nor are `IN (subquery)`, a `CASE` operand and the arguments of other functions as such (a column next to a comparison or an arithmetic operator is found wherever it is, `CASE WHEN a.price > 5` included): the cautions above are the only ones a view gets for them. SQLite does not look at the tables a view reads until the view is queried, so a view that reads a column that was not output (a generated column) restores, and fails when it is queried.
- A column type with no SQLite counterpart makes the run fail instead of guessing.

### PostgreSQL output

`--target postgres` writes the same one-record-per-line `INSERT`s, with the same splitting and determinism, in SQL that PostgreSQL runs. One MySQL database becomes one **schema** of the same name, so several databases fit into one PostgreSQL database. The output was restored into PostgreSQL 14 to 18; see [Compatibility](#compatibility). For each database, three kinds of files are written:

| File | Content |
| --- | --- |
| `<db>.00-schema.sql` | `CREATE SCHEMA IF NOT EXISTS`, then one `CREATE TABLE` per table (by name), each followed by its `CREATE [UNIQUE] INDEX` statements |
| `<db>.10-data.<table>.sql` | The table's `INSERT` statements, in one transaction |
| `<db>.90-constraints.sql` | The foreign keys (`ALTER TABLE ... ADD CONSTRAINT`), always written, with no statement when there is none. A foreign key between two databases is in the file of the one whose file name sorts later (see below) |

The foreign keys are in the last file because the data files run in table-name order, which no foreign key respects. Every file sets what it needs itself (`client_encoding`, `standard_conforming_strings`, `TimeZone = 'UTC'`, `search_path`), because the official image runs each file in a session of its own, so they restore with the official image's `/docker-entrypoint-initdb.d` (or `psql -f` on each file in file name order) into an empty database. Restoring into a schema that already has the tables fails.

- **Types** keep every value exact. `TINYINT(1)` (`BOOLEAN`) becomes `boolean`; every other `TINYINT`, `SMALLINT`, `MEDIUMINT`, `INT`, `BIGINT` and `YEAR` becomes the narrowest PostgreSQL integer type that holds the whole range (`TINYINT UNSIGNED` is `smallint`, `INT UNSIGNED` is `bigint`, `BIGINT UNSIGNED` is `numeric(20,0)`). `DECIMAL(p,s)` is `numeric(p,s)`, `FLOAT` is `real`, `DOUBLE` is `double precision`, `BIT(n)` is `bit(n)`, `CHAR(n)` and `VARCHAR(n)` are `varchar(n)` (PostgreSQL's `char(n)` pads, MySQL's does not), the text types, `ENUM` and `SET` are `text`, `JSON` is `json`, binary and spatial types are `bytea`, `DATE` is `date`, `DATETIME(n)` is `timestamp(n)`, `TIMESTAMP(n)` is `timestamptz(n)` and `TIME(n)` is `interval(n)` (its range, -838:59:59 to 838:59:59, is wider than a time of day).
  - Only a plain `TINYINT(1)` is `boolean`, which is what MySQL 8.0.19 and later reports as `tinyint(1)`; `TINYINT(1) UNSIGNED` is reported as `tinyint unsigned` and becomes `smallint`. A `TINYINT(1)` row holding anything but 0 or 1 makes the run fail.
- `NOT NULL`, the primary key, `UNIQUE` keys, ordinary indexes (with `DESC`) and literal defaults (and `DEFAULT CURRENT_TIMESTAMP`) are carried over. Primary keys and indexes are named `<table>__<index>` (the primary key is `<table>__PRIMARY`); if that collides with another table or index name, the run fails. MySQL allows 64 characters in each of the table and index names, so `<table>__<index>` can pass PostgreSQL's 63-byte limit. Such a name is shortened, with a warning that gives both names: it keeps the start of the name (cut between characters, never inside a UTF-8 sequence) and ends in `_` and the first 8 hex digits of the SHA-256 of the whole `<table>__<index>`, 63 bytes at most. A name within the limit is never changed, and the same input always gives the same name. If a shortened name collides with another name, the run fails.
- A table name is allowed 64 characters in MySQL, which is more than 63 bytes for a multibyte name. Such a table is shortened by the same rule (applied to the table name alone, with a warning that gives both names, once per table, in table order, before the other warnings of the schema file), in the SQL only: `CREATE TABLE`, the `INSERT`s, and a foreign key's own table and target all use the shortened name. The file names are made from the MySQL name and do not change, and neither does the name of an index: `<table>__<index>` is built from the table's MySQL name and then shortened, as above. The run fails only if a shortened table name equals another table's PostgreSQL name (or an index's, as above). A view that reads a table whose name is over the limit is not output (a name over the limit in a view is refused).
- A column name is allowed 64 characters in MySQL, so it too can be over 63 bytes. It is shortened by the same rule (applied to the column name alone), in the SQL only: `CREATE TABLE`, the column list of an `INSERT` (written when the table has a generated or `INVISIBLE` column), the indexes and the primary key, and both sides of a foreign key all use the shortened name. Each shortened column gets a warning with the `table` attribute that gives both names (``table `t`: column `...` is named `..._1a2b3c4d` in PostgreSQL (over 63 bytes)``), once per column, in table order and then column order. The run fails only if two output columns of one table get the same PostgreSQL name (a generated column is not output); the same name in two tables is fine. A view that reads a column whose name is over the limit is not output (a name over the limit in a view is refused).
- A foreign key name is allowed 64 characters in MySQL, so it can pass the limit too. It is shortened by the same rule (applied to the name alone, with a warning that gives both names), for a foreign key that is output. PostgreSQL keeps constraint names unique within a table, so a shortened name that equals another foreign key's name, or the table's primary key name (`<table>__PRIMARY`), fails the run.
- A line break inside a string value is written as an `E'a\nb'` string, so one record stays on one line.
- MySQL's `AUTO_INCREMENT` is not carried over: the column is a plain integer, the counter is not restored (as in the MySQL output), and a later `INSERT` has to give the key. Comments, character sets and collations are dropped.
- **A foreign key between two databases is output**, as a foreign key of one schema onto a table of another. It is written in the constraints file of the database whose file name sorts later (byte order, as `LC_ALL=C` sorts; the files must be restored in that order, which a locale that ignores punctuation in file names can change), because that file runs after the schema and data files of both. With `a` and `b` that is `b.90-constraints.sql`, for the keys from `a` to `b` and from `b` to `a` alike. No file is added. The choice follows the file names, not the order the databases are named on the command line, so the output does not change with it. A dump of one database, or of databases without such keys, is the same as before. A foreign key into a database that is not part of the dump is reported and not output, as the other keys PostgreSQL cannot take (below). Checked on PostgreSQL 14 to 18.
- **A value or name PostgreSQL cannot hold fails the run** with the table and column named: a NUL byte in text, a zero or partial date (`0000-00-00`, `2024-00-10`), a database name over 63 bytes (a table, column, index or foreign key name is shortened instead, see above), a database name starting with `pg_` that `--pg-schema` does not rename (the error names the flag), a column type with no PostgreSQL counterpart.
- **`--pg-schema DB=SCHEMA` names the schema of a database.** PostgreSQL reserves names starting with `pg_`, so a database such as `pg_app` cannot become a schema of the same name; `--pg-schema pg_app=app` makes it the schema `app` (the flag may be repeated). The new name is used in the SQL only: `CREATE SCHEMA`, every file's `search_path`, and the schema-qualified table names of a foreign key between two databases. The file names are still made from the database name (`pg_app.00-schema.sql`), so which file holds a cross-database foreign key (the one whose file name sorts later) does not change. The name is never chosen automatically, so the output of a run without the flag is what it was.
- **Not output, with a warning for each** (a `WARN` record on standard error with the attribute `database=db`, see "Warnings"; the dump continues): generated columns (their values are not dumped either), `ON UPDATE CURRENT_TIMESTAMP`, default expressions other than `CURRENT_TIMESTAMP`, `FULLTEXT` and `SPATIAL` indexes, indexes with an expression key part or on a generated column, CHECK constraints, the views that cannot be converted (below), and foreign keys that PostgreSQL cannot take: into a database that is not part of the dump (`references database ..., which is not dumped`), onto a table that is not output, onto columns that are not a primary or unique key (InnoDB accepts any index, PostgreSQL does not), or onto a generated column. A prefix index (`col(10)`) is created on the whole column, which is also reported. Triggers, stored routines and events are not output either, with a warning for each (their bodies are MySQL syntax).
- **Views are converted by an allow list, as for SQLite** (see the SQLite section for the words that pass). The `ALGORITHM`, `DEFINER` and `SQL SECURITY` clauses and the character set introducers are dropped; identifiers are quoted with `"`; `IF(a,b,c)` becomes `CASE WHEN a THEN b ELSE c END`, `IFNULL` becomes `COALESCE`, and `CONCAT(a,b)` becomes `(CAST(a AS text) || CAST(b AS text))` (a string literal is not cast); `LIMIT n,m` becomes `LIMIT m OFFSET n`. `ROUND()` is not converted (PostgreSQL rounds only `numeric` to a number of digits). The views are written at the end of the schema file, in dependency order. PostgreSQL checks a view when it is created, and a view it refuses would stop the restore, so the shapes that are refused (most of them certain to be refused, and a few that PostgreSQL would accept, noted below) are **not output**, with a warning that names the reason: a boolean column (`TINYINT(1)`) used as a number (compared with a number, in arithmetic, or as an argument of `SUM()`, `MIN()`, `CONCAT()` and the like; MySQL prints `WHERE flag` as `flag <> 0`, so that is refused too), and a `SELECT` of a column that is not in the `GROUP BY` (PostgreSQL accepts that only for the columns of a primary key that is wholly grouped; an expression of grouped columns such as `a + 1` is refused too, though PostgreSQL would accept it, and so is `WITH ROLLUP`, with the same reason; subqueries are not checked), a read of a generated column (it is not output), and a `LIMIT` number that PostgreSQL's `bigint` cannot hold (MySQL's `LIMIT n,18446744073709551615`). The other cases of the SQLite section (another function, `WITH CHECK OPTION`, a read of another database, a view that reads a view that is not output) and a view whose name is already used by a table or an index are not output either. A view that is output but may give another result than in MySQL (a string literal, `LIKE`, `GROUP BY`, `ORDER BY`, `DISTINCT`, `UNION`, `/`, `%`, `SUM()`, `AVG()`, `UPPER()`, `LOWER()`, `SUBSTR()`) gets a warning that says so: PostgreSQL compares and sorts text by its own collation (the collations of MySQL are not carried over), puts `NULL` last in an ascending order, and divides two integers as integers. A mismatch of types that cannot be seen from the text (for example `UPPER()` of a number, which MySQL accepts) is not found, and the view fails when the file is restored. Checked on PostgreSQL 14 to 18.

### MariaDB

A server that reports itself as MariaDB is read as MariaDB. It is not rejected by version: 10.11 and 11.4 are the versions it was tested on, and other versions are untested. [Compatibility](#compatibility) shows which combinations of source, output and restore destination were tried.

- **The output is MariaDB's own.** `CREATE TABLE` and `CREATE VIEW` are written as MariaDB's `SHOW CREATE` prints them (for example `current_timestamp()`, `int(11)`, `JSON` as `longtext` with a `CHECK`, and `CREATE DATABASE` with MariaDB's default collation). Restore the default `--target mysql` output of a MariaDB server into MariaDB. **It is not meant for MySQL**: for example, 11.4's default collation `utf8mb4_uca1400_ai_ci` does not exist in MySQL, and MySQL's `utf8mb4_0900_ai_ci` does not exist in MariaDB, so the statement fails on the other server. No conversion is made between the two.
- **Views** are ordered by their dependencies, which are read from `information_schema.VIEWS` (MariaDB has no `VIEW_TABLE_USAGE`). The account needs the `SHOW VIEW` privilege (it already does, for `SHOW CREATE VIEW`).
- **Sequences and system-versioned tables stop the run.** A `SEQUENCE` and a table `WITH SYSTEM VERSIONING` (`information_schema.TABLES.TABLE_TYPE` `SEQUENCE` / `SYSTEM VERSIONED`) are not output, and a plain `SELECT` would lose the history rows of the latter, so the run fails before any file is changed (see [Failure handling](#failure-handling)) and names the table. Drop it, or dump from a database without it.
- **Defaults** are read as MariaDB reports them, so `--target sqlite` and `--target postgres` get the same `DEFAULT` clauses as from MySQL (`current_timestamp()` becomes `CURRENT_TIMESTAMP`; other expression defaults are left out with a warning).

### MySQL 5.7

A server whose version starts with `5.7.` is read as MySQL 5.7. **Only 5.7.44 was tested** (the session settings were also tried on 5.7.21); other 5.7 releases are untested. MySQL 5.6 is read the same way (see [MySQL 5.6](#mysql-56)); 5.5 and earlier are refused. [Compatibility](#compatibility) shows which combinations of source, output and restore destination were tried.

- **The output is 5.7's own.** `CREATE TABLE` is written as 5.7's `SHOW CREATE` prints it: integers keep their display width (`int(11)`, `bigint(20) unsigned`), and a database or table made with the stock `latin1` default says `DEFAULT CHARSET=latin1`. No conversion is made. Rows are read as `utf8mb4`, so the data of a `latin1` column is exact. The default `--target mysql` output restores into 5.7, and into MySQL 8.4 for the schemas tested; a zero-date default such as `DEFAULT '0000-00-00 00:00:00'` (a second `TIMESTAMP NOT NULL` column when `explicit_defaults_for_timestamp` is `OFF`, the 5.7 default) restores into 8.4 as well (8.0 was not tried), although 8.4's own `sql_mode` refuses it with `Invalid default value`: the `SET SQL_MODE='NO_AUTO_VALUE_ON_ZERO'` in every file's header replaces the session's mode, which drops `NO_ZERO_DATE` and strict mode. A restore that skips the header (pasting only the `CREATE TABLE`) fails on 8.x.
- **`show_create_table_verbosity` is not set.** 5.7.21 and earlier do not have it, and the version is not told apart. On 5.7.22 and later a server with the variable set to `ON` globally adds the default `ROW_FORMAT` to `SHOW CREATE TABLE`, so the output follows that setting (this is untested).
- **Views** are ordered by their dependencies, which are read from `information_schema.VIEWS` (5.7 has no `VIEW_TABLE_USAGE`), as for MariaDB. The account needs the `SHOW VIEW` privilege.
- **Defaults** `CURRENT_TIMESTAMP` and `CURRENT_TIMESTAMP(n)` of a `TIMESTAMP` or `DATETIME` column are expressions, so `--target sqlite` and `--target postgres` get `DEFAULT CURRENT_TIMESTAMP` as from 8.x. The same text in a string column stays a string.
- **Foreign keys** without `ON DELETE` / `ON UPDATE` are reported by 5.7 as `RESTRICT`, and by 8.x as `NO ACTION`. `--target sqlite` and `--target postgres` write the word the server reports, so the same schema gives `RESTRICT` from 5.7 and `NO ACTION` from 8.x. Both load in SQLite and PostgreSQL, and they differ only in when PostgreSQL checks them (not with a deferred constraint).
- 5.7 has no `INVISIBLE` columns, expression keys or `CHECK` constraints (a `CHECK` is parsed and dropped by the server), and it ignores `DESC` in an index, so none of them is in the output.
- **TLS:** the official 5.7 image offers only RSA key exchange cipher suites, which Go 1.22 and later do not enable by default, so the default `--ssl-mode preferred` fails with `tls: handshake failure` against it (it does not fall back to clear text). Use `--ssl-mode disabled`, or run `mysqldance` with `GODEBUG=tlsrsakex=1` (the integration tests do). The 5.7.21 image offers TLS 1.1 at most, below the TLS 1.2 minimum, so it needs `--ssl-mode disabled`.

### MySQL 5.6

A server whose version starts with `5.6.` is read as MySQL 5.7 is: the same catalog queries, session settings and view ordering (see [MySQL 5.7](#mysql-57)), with no code of its own. **Only 5.6.51 was tested** (the last release of the official image); other 5.6 releases are untested, and 5.5 and earlier are refused with `MySQL 5.6 or later (or MariaDB) is required`. [Compatibility](#compatibility) shows which combinations of source, output and restore destination were tried.

- **The output is 5.6's own**, as for 5.7: `int(11)`, `DEFAULT CHARSET=latin1` for the stock default, no conversion. `DATETIME(n)` and `TIMESTAMP(n)` (5.6.4 and later) and `DEFAULT CURRENT_TIMESTAMP(n)` come out as on 5.7. The default `--target mysql` output restores into MySQL 8.4 and MariaDB 10.11 for the schemas tested.
- **Zero dates are common.** 5.6's default `sql_mode` is not strict, so `0000-00-00` and `2020-00-10` can be stored, and with `explicit_defaults_for_timestamp` `OFF` (the 5.6 default) the second `TIMESTAMP NOT NULL` column gets `DEFAULT '0000-00-00 00:00:00'` by itself. `--target mysql` and `--target sqlite` write them as they are, and the `SET SQL_MODE` in each file's header lets them restore into a strict 8.4 or MariaDB (as for 5.7). **`--target postgres` fails** on a zero date (`is not a date and time PostgreSQL accepts`) and leaves a zero-date default out with a warning.
- **TLS:** the official 5.6 image starts with TLS disabled (it makes no certificate), so the default `--ssl-mode preferred` **silently falls back to clear text**, and the password and every row travel unencrypted. Use `--ssl-mode required` to make that a failure. A 5.6.51 server given a certificate (`--ssl-ca`, `--ssl-cert`, `--ssl-key` on the server) connects with TLS 1.2, the minimum `mysqldance` asks for; earlier 5.6 releases may not offer it.
- 5.6 has no generated columns, `JSON`, `INVISIBLE` columns, expression keys or `CHECK` constraints, ignores `DESC` in an index, and allows one trigger for each event of a table.
- `show_create_table_verbosity` is not set (5.6 does not have it), as for 5.7.

### Splitting large tables

With `--rows-per-file N`, the rows of a table (already in the order described under "Determinism and ordering") are cut into several data files, so that one huge file does not have to be reviewed or stored as a whole. By default (`0`) nothing is split.

| File | Content |
| --- | --- |
| `<db>.10-data.<table>.sql` | The table in one file: no split requested, or the cut produced only one file |
| `<db>.10-data.<table>.0001.sql`, `.0002.sql`, ... | The table in two or more files, in row order |

- Each file has the same fixed header, so it also runs on its own, and ends with a closed `INSERT`. Loading the files in lexicographic file name order restores the table, as before.
- The part number has at least four digits. With 10,000 parts or more, every part of that table uses the wider width, so the lexicographic order stays the numeric order.
- A file ends after a row whose primary key hash (FNV-1a, mixed) modulo `N` is zero, so on average a file holds `N` rows (the sizes vary; there is no upper bound, because a cap would make the cuts depend on position). A table without a primary key uses the columns it is ordered by instead, and a table with no usable key, or whose key includes a generated column, hashes the whole row. With a key, updating a non-key column never moves a boundary, and the diff is that one row; with the whole row hashed, updating any column of a row can move a boundary. Adding or deleting a row moves only the boundary next to it (changing the key counts as a delete plus an add).
- Growth changes names: a table that grows from one file to several is written as `<table>.0001.sql`, `.0002.sql`, ..., and `<table>.sql` is removed as a stale file. The part numbers of the later parts shift when a boundary appears or disappears, so a Git diff may show them as renames.

### File name escaping

In file names, database and table names keep only ASCII letters, digits, `_` and `-` as they are; every other byte (`.`, `%`, spaces, each byte of non-ASCII UTF-8, and so on) becomes `%XX` (uppercase hex). Examples: `my.db` → `my%2Edb`, `日本` → `%E6%97%A5%E6%9C%AC`. Because the separator `.` never appears inside a name, databases that share a prefix, such as `mydb` and `mydb2`, can live in one directory without breaking the lexicographic order of each database's schema → data files.

- **255-byte limit**: a non-ASCII name grows to roughly 9 bytes per character, so a file name can pass 255 bytes. Only then, the longer of the escaped database part and the table part is shortened: its head is kept (never cut inside a `%XX`), followed by `~` and 16 hex digits of the SHA-256 of the whole escaped name (`~` is always escaped in a real name, so a shortened name cannot equal an unshortened one). A database part is shortened to 100 bytes and is the same in every file of the database, so the files still sort together, schema first; the table part is then shortened as far as the rest of the name needs (the part number of a split table counts too). File names within the limit do not change, and neither does anything inside the files. Each shortening is logged as a warning with the original and the shortened name. The run fails, and the output directory is left unchanged, only if shortened names collide (see below) or a name cannot be brought within 255 bytes.
- **Names differing only in case**: if two output file names become identical when lowercased, such as `Users` and `users` (across all databases in one run), the run fails. This prevents files from overwriting each other on case-insensitive file systems. `--case-safe-names` avoids the failure: it also escapes the ASCII upper-case letters as `%XX` (uppercase hex, `A` → `%41`), so `Users` becomes `%55sers.sql` and `users` stays `users.sql`. What stays literal is lower-case and the letters of an escape are always upper-case hex, so two different names never give names that differ only in case. The database part is escaped the same way in every file of the database, so the schema file still sorts first; the 255-byte limit above applies to the escaped name (an upper-case letter now takes 3 bytes). The flag is off by default so the file names of existing dumps do not change. A re-dump counts the files of a database in both forms as its own, so switching the flag, in either direction, removes the files of the other form as stale. The names inside the files do not change.

## Determinism and ordering

- For the same data, every file is byte-for-byte identical across runs.
- Row order: primary key; if there is none, the first NOT NULL unique key (by index name in lexicographic order); if there is neither, the byte order of each row's output string. String keys are compared as binary, not by collation.
- With `--mask-rules` (see "Masking rows"), the same holds for the transformed rows: the rules use no time, randomness or map order, and a table without a key is ordered by the text of its transformed rows. A table whose ordering key (the primary key, else the first NOT NULL unique key) has a transformed column is ordered by the **transformed** key, not the original one: the rows are read, transformed and sorted (through the temporary files of `--sort-memory`, as for a table without a key) and then written, so the order of the original values is not leaked and a change of one row moves only that row. The new key is compared as the server compares the key (strings as binary, integers as numbers, column by column), whatever `--jobs` and `--sort-memory` are. A key with a column of another type (`DECIMAL`, `FLOAT`, `BIT`, a date, `ENUM`, a binary type) is refused before the dump when one of its columns is transformed.
- `INSERT` statement boundaries are decided by row content (a hash) and by `--max-insert-bytes`, so updating one row normally changes just that row in the diff (one deletion plus one addition). Adding or deleting rows only changes the area around them. The size limit counts the bytes since the previous cut, so a row whose size changes near the limit can move the size cuts after it, up to the next hash cut. The hash is FNV-1a followed by a mixing step, so statements average `--rows-per-insert` rows for any value, even or odd, and for rows with a common tail. The mixing step moved the `INSERT` boundaries for every `--rows-per-insert` value, so the first dump after the upgrade differs from an older one in where statements start and end (a one-time large diff); later dumps are stable.
- Value formats: strings are `'...'` (with `\`, `'`, `"`, newlines, NUL and so on escaped); `BLOB`, `BINARY`, `VARBINARY` and `GEOMETRY` are `0x` followed by hex (empty is `''`); `BIT` is `b'...'`; NULL is `NULL`. Times are read and written with `TIME_ZONE='+00:00'`.
- `FLOAT` and `DOUBLE` come back with the same bits after a restore, `-0` included. A `DOUBLE` is written as the server prints it, except that `-0` is written `-0e0` (a bare `-0` is the integer 0 negated, which loses the sign). The server prints a `FLOAT` with only 6 significant digits, which loses bits, so a `FLOAT` is read as its exact `DOUBLE` value (`col * 1e0`) and written in the shortest notation that gives the same single-precision value: `0.1` stays `0.1`, and a value that needs more digits gets them (`0.33333334`, where an earlier version wrote `0.333333`). Large and small values use an exponent (`16777216` is `1.6777216e+07`; an earlier version wrote the server's `16777200`). The first dump after the upgrade therefore differs from an older one in the cells of such `FLOAT` values and `-0`; later dumps are stable. In a table with no key, rows are ordered by their output text, so rows with such a `FLOAT` may also move once. With `--target postgres` the same holds for `real` and `double precision`, except that `-0` is written `'-0'` (a quoted string, which PostgreSQL reads as a float; a bare `-0` and a numeric `-0e0` both lose the sign there); an earlier version wrote a bare `-0`, so the first dump after the upgrade differs in those cells only.
- The `DEFINER=...` clause of views, triggers, stored routines and events is not written by default (they are created as the restoring user); `--definer=keep` writes it.
- Reads use a single connection and a single transaction (`REPEATABLE READ` with `START TRANSACTION WITH CONSISTENT SNAPSHOT`) for all databases, so every table of every database is from the same point in time. With `--jobs` above 1 there are several such connections, started at one point in time (see "Parallel reads"). Schema objects are read from the catalog (`information_schema`, `SHOW CREATE`), which the snapshot does not cover, so DDL run during the dump may still show up.
- The reading connection pins `sql_mode=''`, `sql_quote_show_create=1` and `show_create_table_verbosity=0` at session level, so output does not change even if the server's default `sql_mode` has `ANSI_QUOTES` (identifiers would become `"t"`, which cannot be restored) or `PAD_CHAR_TO_FULL_LENGTH` (`CHAR` values would be padded with spaces).
- A table with a column that cannot be read because only column-level privileges exist (`GRANT SELECT (c1, c2) ON ...`) is an error rather than silently dropping the column (the columns of `SHOW CREATE TABLE` are cross-checked against `information_schema.COLUMNS`).

### Non-InnoDB tables and the read lock

The snapshot transaction does not cover tables of non-transactional engines (MyISAM and so on). So when any base table of any dumped database is not InnoDB, the tool runs `FLUSH TABLES WITH READ LOCK` first, then starts the snapshot, and holds the lock until the run has finished reading and writing the files (the connection is closed). Every table is then from the same point in time. If every table is InnoDB, no lock is taken.

- **Effect on the server:** while the lock is held, writes to **all** tables of **all** databases wait (reads are not affected), and `FLUSH TABLES WITH READ LOCK` itself waits for running long statements to finish, which in turn holds up statements that arrive after it. The lock lasts for the whole read, so a large dump stalls writers for that long. Dump from a replica when that matters.
- **Required privilege:** `RELOAD`. On MySQL 8.0 and later the dynamic privilege `FLUSH_TABLES` works in its place (`BACKUP_ADMIN` alone does not); MySQL 5.7 and MariaDB have no `FLUSH_TABLES` privilege (`GRANT` is a syntax error), so they need `RELOAD`. If the account lacks it, the run fails with an error that says so; nothing is written.
- **`--lock-timeout`:** `FLUSH TABLES WITH READ LOCK` is granted only once the statements running at that moment have finished, and statements that arrive meanwhile queue behind it. To keep one long query from stalling the whole server for an unbounded time, the wait is limited to `--lock-timeout` (default `30s`). When it runs out, the lock request is withdrawn (the queued statements go on at once), the run fails with MySQL error 1205 and an error that names `--lock-timeout`, and nothing is written. Then wait for the long statement, raise `--lock-timeout`, or pass `--no-lock`. The tool does not retry. The limit covers only the wait for the lock, not the time the lock is held afterwards. It is applied by setting `lock_wait_timeout` on the locking connection for that one statement, in whole seconds (a fraction is rounded up). `--lock-timeout 0` leaves the server's `lock_wait_timeout` in force, which is one year by default.
- **`--no-lock`:** skips the lock. Non-InnoDB tables are then read without consistency and a warning is printed for each (see "Warnings").
- If a non-InnoDB table is ever read while no lock is held (for example because it appeared after the tool found every table to be InnoDB), the run fails instead of reading it inconsistently; run it again or pass `--no-lock`.

### Excluding tables

`--exclude-table DB.TABLE` drops one table from the output: its `CREATE TABLE`, its data file and its triggers. Without the flag the output is byte for byte what it was. The data file of the table from an earlier dump is deleted as a stale file (see "Re-dumping and removing stale files" below).

- **Views and foreign keys are kept.** A view that reads an excluded table, and a foreign key that references one, are output as they are with `--target mysql`, so restoring may fail unless the table exists on the restore side. Each one is reported as a `WARN` with a `database` attribute: `view ... reads table ..., which is excluded` and `foreign key ... of table ... references table ..., which is excluded` (the latter also has a `table` attribute, the table that has the key). For the other `--target` values the writer's own rules apply, as for any table that is not output. The warnings are given for every `--target`; the text describes the MySQL output, and the other writers handle the reference by their own rules. A view is found by the server's list of what it reads (MySQL 8.0.13 and later) or else by searching its definition for the table name, and only a view of the same database that reads the table directly is checked (a view that reads it through another view is not reported); a view in another database that reads the excluded table is not reported. A foreign key from a table that is itself excluded is not reported.
- **The lock decision still counts it.** Whether the global read lock is taken (when a table is not InnoDB) is decided from every table of the database, excluded or not. Excluding a MyISAM table therefore does not avoid `FLUSH TABLES WITH READ LOCK` and its `RELOAD` privilege; the excluded table is just not read or warned about.

### Masking rows

`--mask-rules FILE` transforms the values of chosen columns as the rows are read, for every `--target`. Only the transformed row is ever written: not to the data files, and not to the temporary files of the sort of a table without a key, whose order is also that of the transformed rows. Without the flag the output is byte for byte what it was.

```yaml
version: 1
rules:
  shop.users.email:        # DB.TABLE.COLUMN
    use: fixed
    value: masked@example.invalid
  shop.users.phone:
    use: nullify
  shop.users.nickname:
    use: hash_keep_shape
  shop.users.mail:         # LOCAL@example.invalid, as long as the old address
    use: hash_email
  shop.users.referrer_code:  # a UNIQUE column that shop.orders.referrer_code references:
    use: hash_keep_shape     # both sides get the same rule and the same domain
    domain: referrer
  shop.orders.referrer_code:
    use: hash_keep_shape
    domain: referrer
  shop.users.profile:      # a JSON column: a rule per path
    paths:
      $.email:
        use: hash_keep_shape
      $.phones[*]:
        use: hash_keep_shape
```

A key is `DB.TABLE.COLUMN`: the database is the part before the first dot, the column the part after the last, and the table (which may contain dots) lies between. The database and table names are compared as the server compares them (`lower_case_table_names`), the column name without regard to case. One column has at most one rule. Every problem in the file and against the databases is reported together, before anything is written: a database that is not dumped, a table that does not exist, is a view or is left out by `--exclude-table`, a column that does not exist or is generated, a transform that does not apply to the type of the column, and the cases below.

- **`fixed`** needs `value`, written as a YAML string, integer, decimal number or boolean, and writes it in place of every value that is not NULL (NULL stays NULL). It applies to the string types (`CHAR`, `VARCHAR`, the `TEXT` types), the integer types, `DECIMAL`, `FLOAT`, `DOUBLE`, `DATE`, `DATETIME`, `TIMESTAMP`, `TIME` and `YEAR`; not to `BIT`, the `BLOB` and `BINARY` types, `JSON`, `ENUM`, `SET` and the spatial types. The value is checked against the column before the dump, and the YAML type must suit the column: a string (quoted, or a plain date) for a string, date and time type and `YEAR`, a number for the numeric types (`"12"` for an integer column is an error); a boolean is accepted for a `TINYINT(1)` column only, as 1 or 0. A string must fit `CHAR(n)` / `VARCHAR(n)` in characters (the `TEXT` types in bytes) and the character set of the column: anything but ASCII needs `utf8mb4`, `utf8mb3` or `utf8` (the last two cannot hold a character outside the basic multilingual plane). An integer must be in the range of the type (`UNSIGNED` counts), a `DECIMAL(M,D)` must fit in M digits and D decimals (it is written with D decimals), a `FLOAT` or `DOUBLE` must be finite and in range, and a date or time must be valid in the format of the type (`YYYY-MM-DD`, `YYYY-MM-DD HH:MM:SS[.ffffff]`, `[-]HH:MM:SS[.ffffff]`, four digits for `YEAR`) with at most as many fraction digits as the column has (it is written with exactly that many). Numbers are read from their text, so no digit of a `DECIMAL(30,10)` is lost.
- **`nullify`** takes no argument and writes NULL; it applies to every type. A column that is NOT NULL is an error.
- **`hash_keep_shape`** takes no argument and needs a salt. It applies to `CHAR`, `VARCHAR` and the `TEXT` types (not to `BINARY` / `BLOB`, `JSON`, `ENUM`, `SET` or the numeric and date types). It replaces each character of a value that is not NULL with another of the same class, chosen by `HMAC-SHA256(salt, value)`, so the same value always gives the same output and the value keeps its length in characters and in bytes (a `CHAR(n)` / `VARCHAR(n)` column still holds it). The classes are: a digit stays a digit, `A-Z` an upper case letter, `a-z` a lower case letter, hiragana (U+3041 to U+309F) hiragana, katakana (U+30A1 to U+30FF, the prolonged sound mark and the middle dot included) katakana, a kanji a kanji, an emoji (or any other character of four bytes) an emoji, any other character of two bytes a letter of Latin Extended-A, and any other character of three bytes a kanji. The other ASCII characters (punctuation, spaces, line breaks and other control characters) are kept as they are, so `03-1234-5678` becomes something like `47-8213-0955` and the shape of an e-mail address or a phone number survives; what this tells is the position and kind of the punctuation, and the pattern of the classes. NULL stays NULL and the empty string stays empty. A value that is not valid UTF-8 is an error (its length could not be kept), and so is a value with a character other than ASCII in a column whose character set is not `utf8mb4`, `utf8mb3` or `utf8` (the characters it writes may not exist in that character set); a value with only ASCII is fine in any character set. The key is the same for every column that has no `domain`: one value is one value in every column and table (it is `HMAC(salt, "mysqldance/mask/v1", "hash_keep_shape", version)`, then the value); a rule with a `domain` has the key of that domain (see "Domains and foreign keys"). It is **not** one to one: two different values can give one output (a one-digit string has 10 possible outputs), a short value can map to itself, and the transform does not look at the collation, so values that the collation treats as equal can differ in the output, and values that differ can become equal. It can be used on the columns of a `UNIQUE` index, where a collision stops the dump (see "Columns of keys" and "Collisions on a unique index").
- **`hash_email`** needs a salt and takes one optional argument, `host` (a string, default `example.invalid`): 1 to 253 bytes of ASCII letters, digits, `.` and `-`, with no `@`; anything else is an error before the dump. It applies to the same types as `hash_keep_shape` (`CHAR`, `VARCHAR`, the `TEXT` types). It replaces a value that is not NULL (and has an `@` somewhere; the place of the `@` does not matter, and the old address is not parsed, only its length is used) with `LOCAL@host`, where `LOCAL` is lower-case letters and digits chosen by `HMAC-SHA256(salt, value)` (the key is the one of the transform alone, the same in every column and table, so an address gives one output everywhere). `LOCAL` is as long as it takes for the whole value to keep its length in **bytes** (the length of the old value, less the `@` and the bytes of `host`), so a `CHAR(n)` / `VARCHAR(n)` column still holds it, whether the old domain was longer or shorter than `host` and whatever characters the old local part had. Use a domain that cannot reach a real person (`example.invalid`, or `example.com` and the other names RFC 2606 reserves) so that a test environment sends no mail to a customer. What is lost: the old domain, the case and the symbols (`.`, `+`, `-`) of the local part, and the way the address was written; what is kept is the length in bytes. NULL stays NULL and the empty string stays empty. A value with no `@` is an error (it is not silently written as it was), and so is one too short to hold `host` (the new local part would have no byte): the message names the `DB.TABLE.COLUMN` and the column type, never the value. It is **not** one to one: two addresses can give one output (a short local part has few possible outputs), so it can be used on the columns of a `UNIQUE` index, where a collision stops the dump (see "Columns of keys" and "Collisions on a unique index"), and on the two sides of a foreign key when both have the same rule and arguments. `domain` (and `when`, `on_null`, `on_collision`) is an error on it, and it cannot be used under `paths`.
- **`keep`** takes no argument and applies to every type. It writes the value as it is, so it does the same as having no rule for the column; it records that someone decided the column needs no masking, which `--strict-columns` asks for. Since it changes nothing, it is also allowed on a column of a key.
- **Rule usage and `--strict-rules`.** When the dump is in place, the log has one record for each rule that calls a transform: `mask rule used` at `INFO` with `rule` (`DB.TABLE.COLUMN`), `path` (for a rule with `paths`, one record for each path that has a transform), `use`, `rows_hit` and `table_rows`. `rows_hit` is the rows the rule was applied to: the column was not NULL (a path: it found a value that is not a JSON `null`; a path that reached many values of one row counts once). It does not compare the output with the input, so a transform that happens to write the same value still counts. `table_rows` is the rows of the table that were read. A rule with `rows_hit=0` on a table with rows is a `WARN` (`mask rule matched no row`) instead, since a misspelled path looks like that (a column that does not exist is already an error before the dump starts): the column is NULL in every row, or the path is in no document. A rule on a column that is legitimately NULL in every row therefore fails `--strict-rules` until the column holds a value; the check cannot tell it from a mistake. A table with no rows is not a sign of a mistake, so its rules are not warned about. `use: keep`, a path with `keep` and a rule that only marks `quasi` are not counted: they cannot miss. The counts are the same with any `--jobs`. **`--strict-rules`** (off by default; it needs `--mask-rules`, alone it is a usage error) makes the run exit with code 1 when the log has such a warning (the `dump finished` record is still written; the error follows it, logged as `masking rule matched no row`, not as `dump failed`). The dump is written whole before it exits (see [Failure handling](#failure-handling)). A run that fails is not judged: its own error is the one reported.
- **`--strict-columns`** (off by default; it needs `--mask-rules`, alone it is a usage error) makes a column without a decision an error. Before the output directory is touched, every column that is output (the columns of the base tables that `--exclude-table` leaves in; not a view, not a generated column) must have a decision: a rule of its own (with any transform, `keep` included) or a `DB.TABLE.*` rule for its table. The columns without one are all listed, as `DB.TABLE.COLUMN` (never a value), in one error. So when a column is added to a table, a dump with `--strict-columns` fails until someone gives it a rule or `keep`. Without the flag, only the columns the rules name are transformed, as before. It is the opposite of a check for rules that match nothing: a rule that names a column that does not exist is an error with or without it.
- **`DB.TABLE.*`** (a wildcard in the column part) means: keep every column of this table that has no rule of its own. Only `use: keep` can be given to it, a rule of its own for a column wins, and it can be written without `--strict-columns` (the result is the same). `DB.*.*` and a `*` in the table part are errors; a table that does not exist, a view and a table left out by `--exclude-table` are errors as for any rule, and so is a second `DB.TABLE.*` for one table. A column named `*` is read as the wildcard, so it cannot be given a rule of its own.
- **Rules per JSON path (`paths`).** A `JSON` column takes `paths` instead of `use`: a map from a path to a rule (`use` and its arguments), and only the values the paths reach are transformed. (MariaDB stores `JSON` as `LONGTEXT`, so its columns are an error here, as for any column that is not of type `JSON`.) A path starts with `$` and is followed by `.key` (letters, digits and `_`, not starting with a digit), `["key"]` (any other key, written as a JSON string with its escapes), `[*]` (every element of an array) and `[n]` (element `n`, counting from 0), and nothing else: a filter, recursion (`..`), a slice, a negative index, single quotes and `$` alone are errors in the file. Two paths of one column must not overlap (one pointing to, or into, what the other points to: `$.a` and `$.a.b`, `$.p[*]` and `$.p[0]`); that is an error too. The rules under a path are `fixed`, `nullify`, `hash_keep_shape` and `keep`; `domain`, `when`, `on_null`, `on_collision`, `quasi` and a nested `paths` are not allowed there. The transform acts on the JSON type of the value it finds, which is known only when a row is read: `hash_keep_shape` takes a string (it works on the decoded text, in `utf8mb4`), `fixed` writes its value in place of a string, a number or a boolean of the same type (a YAML string for a string, a number for a number, `true` or `false` for a boolean; the number must be one that JSON can write, so `.5` and `+1` are errors), and `nullify` writes `null` in place of any value, an object or an array included. A JSON `null` stays `null` under every transform, and a SQL `NULL` column stays `NULL`. A path whose item is not in the document (no such key, an index past the end, `[*]` on an empty array) leaves the row alone. A value that is not what the path needs is an error that stops the dump: the path goes into something that is not an object (for `.key`) or an array (for `[*]` and `[n]`) (a JSON `null` in the middle of a path is such a value), or the transform does not take the type of the leaf. The message names `DB.TABLE.COLUMN` and the path, never a value. Only the bytes of the replaced values change: the order of the keys, the white space, the escapes in the other strings and the digits of the numbers (`12345678901234567890.123456789` stays as it is) are written as they were read, and a new string is written with the least escaping JSON needs (`"`, `\` and control characters as `\u00XX`; the rest as UTF-8). What is not masked: the names of the keys and the structure of the document (which keys and elements exist, the length of the arrays). The key is the one of the transform, as for a column (the same value gives the same output in a column, in another path and in another JSON column), and a rule that needs a salt without one is an error before the dump. A document is read once, with a scanner of its own, and costs about two copies of the cell in memory while it is rewritten; there is no limit on the size of a cell. The text of every string of the document is checked (an escape for half of a surrogate pair, or a byte that is not UTF-8, stops the dump with an error that holds no value), whether or not a path goes into it. A `UNIQUE` index over an expression of a JSON column (a functional index, or one over a generated column) is not looked at by the collision check, so two documents whose values collide after `hash_keep_shape` show up when the files are restored.
- **Columns of keys.** `fixed` cannot be used on a column of the key the rows are ordered by (the primary key, else the first NOT NULL unique key), of any `UNIQUE` index (a prefix counts), or on the child side of a foreign key: every row would get the same value. `hash_keep_shape` and `hash_email` can be used on the child side of a foreign key when the parent column has the same rule and arguments, and the same domain for `hash_keep_shape` (see below); otherwise a row would lose its parent. They can be used on the columns of a `UNIQUE` index, **the primary key and the key the rows are ordered by included**, with the check below, except where the check cannot be made: an index that indexes only a prefix of a column (any column of it), and an index that has an expression or a generated column, are refused before the dump. When the transformed column is in the key the rows are ordered by, the rows are written in the order of the new key (see "Determinism and ordering"), so every column of that key must be a character or an integer type (`CHAR`, `VARCHAR`, the `TEXT` types, `TINYINT` to `BIGINT`, signed or unsigned), and a key with a `DECIMAL`, `FLOAT`, `DOUBLE`, `BIT`, date, `ENUM`, `SET` or binary column is refused before the dump. Strings are compared by the bytes of the value as written (UTF-8), which is the server's order only for a column of character set `ascii`, `utf8`, `utf8mb3` or `utf8mb4`; a key with a string column of another character set (`latin1` included, whose bytes `0x80` to `0x9F` sort differently) is refused before the dump too. A column that another table of the dump references (the parent side of a foreign key) can be transformed only when every child column of those keys has the same rule, with the same transform, the same arguments and the same `domain` (see "Domains and foreign keys"); otherwise its children would lose it. `nullify` can be used on a nullable column of a `UNIQUE` index and on a nullable child side of a foreign key, since NULLs neither collide nor need a parent. The message names the kind of key. Foreign keys from a table left out of the dump, and from a database that is not dumped, are not seen.
- **Collisions on a unique index.** Two different values can give one output of `hash_keep_shape` or `hash_email`, and the output keeps the length of the input, so a collision is not avoided by making the value longer: the dump stops with an error. For each `UNIQUE` index (the primary key included) that has a column with a `hash_keep_shape` or `hash_email` rule, the dump compares the rows after the transform, as it reads them: the key of a row is the SHA-256 of its values in the columns of the index (columns that are not transformed are part of it), the first 16 bytes of which are sorted (in memory, or in the scratch files of `--sort-memory` once they do not fit; only these hashes are held, never a value read or a value written) and then compared. A row with a NULL in a column of the index is not compared, as a `UNIQUE` index lets such rows repeat. A column whose collation name has `_ci` is compared without regard to the case of ASCII letters (`A-Z`); every other collation (`_bin`, `_as_cs`, `binary`) compares the bytes. Accents, kana, full-width forms, the case of letters other than ASCII (the Latin Extended-A letters that `hash_keep_shape` writes for a two-byte character have upper and lower case forms) and, for the collations that ignore trailing spaces (`PAD SPACE`: the ones other than `utf8mb4_0900_*`), a trailing space that a collation treats as the same are not detected, so a collision of that kind shows up when the files are restored. Two different keys can share the 16 bytes by chance (about 2^-128 for each pair of rows); that is reported as a collision too, and is ignored. The error names `DB.TABLE`, the index, its columns and the number of rows that are equal to another row (not the number of pairs), and never a value, a position or a primary key. It is a failure of the read (see [Failure handling](#failure-handling)), and the result does not depend on `--jobs`. Whether a column can hold the outputs is not checked before the dump: a short column (a one-digit string has 10 possible outputs) fails when the rows are read.
- **Domains and foreign keys.** `domain: NAME` mixes the name into the key of a transform that uses one (`hash_keep_shape`), so columns that share a domain give one value one output, in any table; columns with another domain, or none, give other outputs (a rule without a `domain` keeps the output it always had). A domain is 1 to 64 characters out of `A-Z`, `a-z`, `0-9`, `_` and `-`, and the case counts; anything else is an error in the file. `domain` is refused where it would do nothing: on `fixed`, `nullify` and `keep` (they use no key), on `hash_email` (its output must not depend on the column), on a rule that has only `quasi`, on a `DB.TABLE.*` rule, on a rule with `paths` and on the rule of a path. The tool never follows foreign keys by itself: only the columns a rule names are transformed. To keep a foreign key whole, give the child column and the parent column it references the same transform, the same arguments and the same `domain` (none on both counts too); that is the only case in which `hash_keep_shape` or `hash_email` is allowed on the child side of a foreign key, and in which a column that other tables reference can be transformed at all. The arguments are compared as written, so an argument spelled out with its default value does not match a rule that leaves it out. The two sides are matched column by column for a key of several columns, and every child column of every key that references the column must match. Anything else (a rule on one side only, another domain or transform, a column that is both the parent of one key and the child of another) is an error before the dump, naming the key. A foreign key that references a primary key (or the key the rows are ordered by) follows the same way: the parent column and every child column take one rule, and the child column may be part of its own primary key. Foreign keys from a table left out of the dump, and from a database that is not dumped, are not seen. The transform hashes the bytes of the value and ignores the collation, while the server matches a foreign key under the collation of the column: if a child holds a value that the collation treats as equal to its parent's but whose bytes differ (`abc` and `ABC` under a `_ci` collation, or a trailing space under a `PAD SPACE` collation), the two sides get different outputs and the key breaks. This is not checked; use it on columns whose values match byte for byte (a `_bin` collation, or values the application keeps in one form).
- **Keys that have no meaning yet.** `when`, `on_null` and `on_collision` are read and checked, but this version gives them no meaning; a rule that has one is an error, never ignored, so that it cannot mask less than it says. The transforms are versioned (the version is part of the key that later transforms derive from the salt), so updating the tool does not change what a transform writes.
- **The salt** is needed only by a transform that uses it (`hash_keep_shape`, `hash_email`); `fixed`, `nullify` and `keep` do not, so they run without one. A rule that uses `hash_keep_shape` or `hash_email` without a salt is an error before the output directory is touched.
- **What is not masked.** The rules apply to the data of rows only. The schema files hold, as they are: the `DEFAULT` and `COMMENT` of columns, the values of `ENUM` and `SET`, `CHECK` expressions, the boundary values of partitions, the literals in the bodies of views, triggers, stored routines and events, and the current `AUTO_INCREMENT` of a table. A `fixed` value or a NULL is not checked against the `CHECK` constraints and the partitions of the table, so one that breaks them dumps fine and fails when the files are restored. Table and column names and the number of rows are not masked either. The order of the rows follows the key: the original order of a table whose key has no rule, the order of the new values for a transformed key (so the order of the original values is not leaked). `hash_keep_shape` keeps the length of each value and the positions of ASCII punctuation, so those are not hidden either.
- **Ordering.** A table with a key is written in the order of its key, whatever its transformed columns hold. A table without a key is sorted by the text of its transformed rows, so the order does not reveal the order of the original values. With `--jobs` above 1 the output is the same as with 1: each table is transformed on its own, and the transform of a column sees the row as it was read.
- **`quasi`** (`quasi: true`, a boolean) marks a column as part of the quasi-identifier that `scan-k` measures (see "Measuring k-anonymity"). It can be written together with `use`, or alone: a rule that has only `quasi: true` (no `use`, no `paths`) is allowed, and a dump does nothing for it. It does not count as a decision for `--strict-columns`. `quasi` cannot be combined with `paths` or written inside a path rule, and `quasi: false` is the same as not writing it (alone it is the error "use is required"). A column that does not exist, is generated, or is in a view or an excluded table is an error, as for any rule, and so is `quasi` on a `DB.TABLE.*` rule.
- **Logs and errors** never show a value of a row: they name the table, the column and the rule.

### Measuring k-anonymity

`mysqldance scan-k --mask-rules FILE [flags] DB [DB...]` measures how well the rows hide among each other. For each table that has at least one column marked `quasi: true` in the rule file, all its marked columns together are the quasi-identifier, and the command counts how many rows share each combination of their values (k is the size of the group a row is in). It prints counts only, never a value, and writes no file (there is no `-o`). It runs in the same kind of snapshot as a dump, on the values in the server, before any masking; measuring the masked files is not supported yet.

```yaml
rules:
  shop.users.zip:
    quasi: true
  shop.users.born:
    use: keep
    quasi: true
```

| Flag | Description |
| --- | --- |
| `-h`, `-P`, `-u`, `--socket`, `--password-file`, `--ssl-mode`, `--ssl-ca` | As for the dump (the password is also read from `MYSQL_PWD`) |
| `--mask-rules FILE` | The rule file (required). The rules are checked against the databases as for a dump, and every column marked quasi is measured. It is an error when none is marked, so a run that measured nothing cannot pass as one that found no fault. No salt is needed |
| `--k N` | `N` is at least 1. Exit with status 1 when a row is in a group of fewer than `N` rows. Without it the command only reports |
| `--format table\|json` | `table` (default) is a text table; `json` is one JSON object per table, one per line |
| `--exclude-table DB.TABLE`, `--no-lock`, `--log-level`, `--log-format` | As for the dump |

The report has one line per table, in the order of the database names, then of the table names. It holds the database, the table, the marked columns, the number of rows and of groups, the smallest k, the number of rows whose k is 1, 2, 3, 4, 5, 6 to 9, 10 to 99 and 100 or more, and, with `--k`, the number of rows whose k is under `N`. A table without rows has no smallest k (`-` in the table, `null` in JSON) and is never a violation. Logs go to standard error, the report to standard output.

**Exit status**: 0 when the measurement ran and there is no `--k` or no row under it; 1 when `--k N` is given and a row is in a group of fewer than `N` rows; 2 when it could not run (a wrong flag, a connection that fails, a rule file that is wrong, a query that fails). These differ from the dump's 0 and 1.

**How it measures.** For each table the server runs `SELECT cnt, COUNT(*) FROM (SELECT COUNT(*) AS cnt FROM t GROUP BY col, ...) g GROUP BY cnt`, so only sizes and counts leave it. A NULL is a value: rows with NULL in the same columns fall in one group. A string column (`CHAR`, `VARCHAR`, the `TEXT` types, `ENUM`, `SET`) is compared byte by byte (`CAST(col AS BINARY)`), so `A` and `a` are two groups; comparing with the collation of the column would put them in one and report a larger k than the data has. The cost is that of reading the whole table plus a temporary table of the groups, once per table, one table at a time (there is no `--jobs`).

**Limits.** The quasi-identifier is one set of columns per table. A combination across tables (a `JOIN`) is not measured, nor are columns of a table that are not marked. A table is measured whole, so a column with a different value in every row (such as a key) makes every k equal to 1.

### Scanning for sensitive values

`mysqldance scan [flags] DB [DB...]` reads the values of the columns and reports where a rule matches: which database, table and column, which rule, and how many rows. It reports counts only. It never prints, logs or returns a value, a part of one, or the position of a row; the output and the logs hold the names of databases, tables, columns and rules (the `id` of a rule), which you may want to keep in mind when you paste them somewhere. It writes no file (there is no `-o`). It reads the values in the server in the same kind of snapshot as a dump (same `--exclude-table`, `--no-lock` and connection flags), before any masking.

| Flag | Description |
| --- | --- |
| `-h`, `-P`, `-u`, `--socket`, `--password-file`, `--ssl-mode`, `--ssl-ca` | As for the dump (the password is also read from `MYSQL_PWD`) |
| `--scan-config FILE` | A gitleaks-compatible TOML rule file. Without it, only the built-in `pii` rules are used. With it, the file decides: no built-in rule is used unless the file says `[extend] useBuiltin = ["pii", "pii-columns"]` |
| `--format table\|json` | `table` (default) is a text table; `json` is one JSON object per finding, one per line |
| `--exclude-table DB.TABLE`, `--no-lock`, `--log-level`, `--log-format` | As for the dump |

The report has one line for each (column, rule) that matched at least one row: `DATABASE`, `TABLE`, `COLUMN`, `RULE`, `ROWS` (rows where the rule matched; a row counts once however many times the rule matched in it) and `SCANNED` (rows of that column that were scanned; a NULL is not scanned). The lines are in the byte order of database, table, column and rule, so the same data gives the same report. Nothing is listed for a column that nothing matched. A rule that matches on the name of the column (`pii-columns`) fires only when the column has a value to scan, so a column that holds only NULL or empty strings is not listed, even if its name is `email`.

The rules see the path `DB.TABLE.COLUMN` as the `path` of a rule and of an allowlist, and the value as the server returns it (a string, a number, a date, the whole text of a `JSON` column, a member of an `ENUM` or `SET`). The built-in rule sets are `pii` (values: e-mail addresses, Japanese and international phone numbers, Japanese postal codes, card numbers, My Number, IP addresses; on by default) and `pii-columns` (the names of columns such as `email` or `last_name`; only with `useBuiltin`).

**What is not scanned.** `BINARY`, `VARBINARY`, the `BLOB` types, `BIT` and the spatial types are not read: the bytes of such a column are not text, and a rule written for text would match them by chance. Generated columns and views are not read either: a scan covers the columns a dump writes, and a view shows the rows of its tables. A generated column that turns a skipped column into text (for example `HEX(blob_col)`) is therefore not seen. A `JSON` column is scanned as one string, not leaf by leaf.

**A finding is a hint.** A rule matches what it was written for, so a report with no finding does not prove that the data holds nothing sensitive: a value in a form no rule knows, a value in a binary column, or a value split over several columns is not found. Equally, a match may be a false positive. The rules are a net, not a guarantee.

**How it reads.** For each table, one `SELECT` of the columns that are scanned, with no `ORDER BY`, so the server sends the rows as they come and the memory used does not grow with the table. Unlike the dump, a table without a key is not sorted and no temporary file is written, so raw values never reach the disk. It still reads every row of every table (sampling is not supported yet), so the cost is that of reading the databases once.

**Exit status**: 0 when the scan ran, also when something was found; 2 when it could not run (a wrong flag, a connection that fails, a rule file that is wrong, a query that fails).

### Parallel reads

With `--jobs N` (N above 1) the rows of N tables are read, rendered and written at the same time, each table on its own connection. The output is the same as with `--jobs 1`, byte for byte; only the time it takes changes. The schema, the table list and the warnings are still read on the first connection, one table after another, so their order does not change either.

All connections must show the same point in time, but each starts its own snapshot. So the tool uses one more connection (N + 1 in all) that holds the global read lock while the snapshots start:

1. `FLUSH TABLES WITH READ LOCK` on the extra connection. Writers wait from here on.
2. Every reading connection runs `START TRANSACTION WITH CONSISTENT SNAPSHOT` while the lock is held, so they all see the same data.
3. If every table is InnoDB, `UNLOCK TABLES` follows at once: the snapshots cover the tables, so they stay consistent. If any table is not InnoDB, the lock is kept until the run is finished, as in "Non-InnoDB tables and the read lock".

- **Required privilege:** `RELOAD` (on MySQL 8.0 and later, `FLUSH_TABLES` also works, as in "Non-InnoDB tables and the read lock"), even when every table is InnoDB (the lock is what aligns the snapshots). Without it the run fails with an error that names `RELOAD` and `--jobs 1`; nothing is written. `--jobs 1` (the default) never needs it for InnoDB-only databases.
- **No `--no-lock`:** `--jobs` above 1 with `--no-lock` is a usage error. Without the lock the snapshots would start one after another and show different points in time, and the tool neither reads such a dump silently nor falls back to one connection silently.
- **Effect on the server:** writers wait from the moment `FLUSH TABLES WITH READ LOCK` is granted until the last snapshot has started, which takes about as long as N connections need to start (tens of milliseconds, in a measurement with 4 connections). `FLUSH TABLES WITH READ LOCK` itself waits for running long statements first, and statements that arrive behind it wait too, for at most `--lock-timeout` (the run fails after that; there the error names `--jobs 1` instead of `--no-lock`, which cannot be used here). For InnoDB-only databases the lock does not last for the read; with a non-InnoDB table it does.
- **Memory:** a table with a primary key or a NOT NULL unique key is streamed (see "Limitations"), so N tables in parallel need no more memory than one (a table whose key a masking rule transforms is sorted instead, like one without a key). A table without a key is sorted with at most `--sort-memory` of rows in memory (the rest goes to temporary files), so up to N such tables use up to N times that at once.
- **Server connections:** N + 1, plus the ones the server needs for itself; `max_connections` must allow them. The upper bound of `--jobs` is 64.
- DDL is not covered, as with one connection: after the lock is released, an `ALTER` or `DROP TABLE` can run while the rows are read.

### AUTO_INCREMENT is not restored

`AUTO_INCREMENT=N` (the counter's current value) is removed from `CREATE TABLE` so that a counter moving by itself does not produce a diff. After restoring, numbering continues from "existing maximum + 1", so if rows at the end were deleted in the past, the next number differs from the original server. The same applies to partitioned tables.

### Warnings

Every warning is a `WARN` record of the log (see `--log-level` and `--log-format`) on standard error; nothing is written to standard output. The record carries a `database` attribute, and a warning that is about one table (the engine and size warnings, what a writer could not carry over from a table: a column, an index, a foreign key, a `CHECK` constraint) also a `table` attribute with the table's name, so `--log-format json` output can be filtered by table. A warning about a view (`view ... reads database ...`, `view ... is not output`, `view ... reads table ..., which is excluded`) is not about a table and has no `table` attribute. A warning about one trigger also has `table` and `trigger`, one about a routine also `routine` and `type` (`PROCEDURE` or `FUNCTION`), and one about an event also `event`. For example, in the text format: `time=... level=WARN msg="table `m` uses the MyISAM engine; ..." database=shop`. The warnings are the same between runs, in the same order; the time of a record (and the `duration` of the `INFO` records below) is what differs.

A `--password-file` that group or others can read (any of the permission bits `0044`) also gets a warning, whose message names the file and its mode (never the contents); the run goes on. Restrict the file, for example with `chmod 600`. The mode is not checked on Windows, where it carries no access rules. The warning is a plain `WARN` record without a `database` attribute, written before the connection is made.

What the MySQL driver itself would write to standard error (for example `i/o timeout` after `--read-timeout`) is also a `WARN` record, with the message `mysql driver`, the driver's text in the attribute `message`, and the `host` and `port` (or `socket`) of the connection; it has no `database` attribute. The text is written as the driver gives it, except that the connection's password, if the text holds it, is replaced with `***`. `--log-level error` hides these records.

### How the snapshot is made

The `INFO` records say how the consistent snapshot was made; `--log-level debug` adds the statements. None of them carries the password or a connection string, and none changes the output files.

| Message | Attributes | When |
| --- | --- | --- |
| `connected` | `host` and `port`, or `socket`; `jobs`; `connections` (with `--jobs` above 1: one more than `jobs`, for the lock) | after the connections are open |
| `global read lock acquired` | `duration`: how long `FLUSH TABLES WITH READ LOCK` waited | only when the lock is taken (a non-InnoDB table, or `--jobs` above 1) |
| `consistent snapshot started` | `jobs`; `global_lock`: `true` when the lock is kept until the end of the run | after `START TRANSACTION WITH CONSISTENT SNAPSHOT` |
| `global read lock released` | `duration`: how long the lock was held | right after the snapshots have started (all tables InnoDB, `--jobs` above 1), or when the run ends |

With one connection and only InnoDB tables, or with `--no-lock`, no lock is taken, so only `connected` and `consistent snapshot started` (`global_lock=false`) appear.

With `--no-lock`, tables that are not InnoDB (MyISAM and so on) cannot guarantee snapshot consistency, so a warning is printed and the dump continues. A table without a primary key or NOT NULL unique key whose estimated row count (`information_schema.TABLES.TABLE_ROWS`) exceeds 500,000 gets a warning that it is far beyond the intended scale and that its rows will be sorted through temporary files, which is slow. A table with a key gets none: its rows are streamed (one whose key a masking rule transforms is sorted like a table without a key, and gets no warning either).

### Progress

Besides the snapshot records, each database and each table is reported as `INFO` records (hidden by `--log-level warn`). A record never carries a row value, the password or a connection string, and none changes the output files.

| Message | Attributes | When |
| --- | --- | --- |
| `dumping database` | `database` | before the first table of the database is read |
| `dump progress` | `rows`, `bytes`, `tables_done`, `tables`, `approx_rows`, `percent`, `rows_per_sec`, `eta`, `running` | every `--progress-interval` while the tables are read (see below) |
| `table dumped` | `database`, `table`, `rows`, `bytes`, `files`, `duration` | when the data files of the table are written |
| `database dumped` | `database`, `tables`, `rows`, `bytes`, `files`, `duration` | when every file of the database is written (not on a failed run) |
| `removed a file of an earlier dump` | `database`, `file` | after each stale file of the database is deleted, in file name order, one database after another. Stale files are deleted last, after every `database dumped` record and after the new files are in place (see "Re-dumping and removing stale files") |
| `removed a temporary file of an earlier run` | `file` | at `DEBUG` level: after each temporary file a killed run left behind is deleted |
| `dump finished` | `databases`, `tables`, `rows`, `bytes`, `files`, `duration` | once, as the last record of a successful run: after every database is written, the files are in place and the stale files are removed (not on a failed run) |

`file` is the name relative to the output directory. A run that deletes nothing logs neither record.

`dump progress` is one record for the whole run, however many tables are read at the same time with `--jobs` above 1. The first one comes when `--progress-interval` has passed, so a run that ends sooner logs none, and none follows `dump finished`. Its attributes:

- `rows`, `bytes`: the rows read and the bytes of data files written so far, over all tables.
- `tables_done`, `tables`: the tables whose data files are written, and the tables to output (views and tables left out with `--exclude-table` are not counted). With several databases, `tables` and `approx_rows` cover the databases read so far, because a database is listed only when its turn comes.
- `approx_rows`: the sum of the estimated row counts (`information_schema.TABLES.TABLE_ROWS`) of those tables. It is an estimate, and for InnoDB it can be far off.
- `percent`: `rows` against `approx_rows`, with one decimal. Because `approx_rows` is an estimate, it stops at `99` once `rows` reaches it. It is left out when `approx_rows` is `0`.
- `rows_per_sec`: the speed over the time since the previous record (or the start).
- `eta`: the remaining time, from `approx_rows` and the average speed since the start. It is left out when `approx_rows` is `0`, when no row has been read yet, and when `rows` has reached `approx_rows` (the estimate was too low, so no time can be promised).
- `running`: the tables being read, as `database.table`, sorted by name and joined with `,`.

The records are written while the files are staged, so, like `table dumped`, they do not mean the files are in place. They carry no row value and do not change the output files.

#### Progress bar

`--progress` chooses between the records above and a bar:

| Value | Shows |
| --- | --- |
| `auto` (default) | the bar when standard error is a terminal, otherwise the `dump progress` records. On a terminal the records of `dump progress` therefore no longer appear unless you ask for `--progress log` |
| `bar` | the bar, even when standard error is not a terminal. The bar is then written as it is, one line redrawn with `\r`, so a file or a pipe receives the carriage returns |
| `log` | the `dump progress` records, every `--progress-interval` |
| `none` | neither the bar nor the records |

With the bar, no `dump progress` record is logged (the bar shows the same numbers), and `--progress-interval` has no effect. The bar is one line on standard error, redrawn every 250 ms with a carriage return and spaces (no ANSI escape sequence, so older consoles work too):

```
[=========>          ]  50.0%  12345 rows  3.0 MiB  1234 rows/s  eta 1m2s  tables 3/10  db.a,db.b
```

- The bar and the percentage come from the same estimate as `percent` above, and are left out when `approx_rows` is `0`; `eta` follows the rules of the record. The speed is the average since the start.
- It is one bar for the whole run, also with `--jobs` above 1. After the counts it names the tables being read, the first three in name order and `+N` for the rest.
- The line is cut to the width of the terminal minus one character (the terminal's own size, else the `COLUMNS` variable, else 80), because a line that wraps cannot be erased with a carriage return.
- Log records still appear while the bar is shown: the bar is erased, the record is written, and the bar is drawn again below it. The bar is erased when the run ends, fails or is interrupted, before the final `dump finished` or error record.

The bar and the records carry no row value, and neither changes the output files.

In `dump finished`, `tables`, `rows`, `bytes` and `files` are the sums of the `database dumped` records (the data files only, as above), and `duration` is the time from just after the output directory lock is taken to the end of the run (opening the snapshot, which comes before the lock, is not included).

`rows` is the number of rows written, `bytes` and `files` are those of the data files of the table (or, in the database record, of all its tables; the schema, routines, triggers, events and constraints files are not counted), and `duration` is the time from the start of the table (or database) to its end (the time of a database also covers reading its schema, routines, triggers and events, and the tables overlap with `--jobs` above 1, so it is not the sum of theirs). With `--jobs` above 1 the tables are written at the same time, so the `table dumped` records come in the order the tables finish, not in table order. The files are written under temporary names first and renamed into place after the last database, so `table dumped` and `database dumped` do not yet mean the files are in place: a run can still fail after them, and then nothing is replaced (see "Failure handling").

## Git generations

`--git-commit` keeps the dumps of earlier days in git, one **generation** for each day, so a past state can be read, compared and restored. `--git-push` sends them to a remote. This is stage 1: the tool records and pushes generations, and does not delete old ones yet (see "Old generations").

**Requirements.** The `git` command must be in `PATH`; the tool calls it and applies your git configuration. It was tested with **git 2.47.3** only. The commands it uses have existed since about **git 2.7** (the newest is `git remote get-url`, used to check the remote for `--git-push`), so 2.7 is the expected minimum, but older versions than 2.47.3 are not tested, and the tool does not check the version: an old git fails with its own error in the `git generation failed` record. A repository owned by another user (a Docker volume, for example) is refused by git 2.35.2 and later (`dubious ownership`); run the tool as the owner, or add the directory to `safe.directory` yourself, as the tool changes no git configuration of that kind.

**The output directory is a repository of its own, for this tool.** The tool moves `HEAD` to a generation branch and cuts every branch from the same empty commit, so it would break a repository that holds other work, such as an application's. It checks, before it connects to the database, that the output directory is the top of its own repository (or that no repository is above it, so that it can run `git init` once the dump is in place). The same check refuses a repository in the middle of a rebase or merge, an `index.lock`, a branch named `daily` or `weekly` (git cannot make `daily/...` beside it), a missing `user.name` / `user.email` (the tool sets no git configuration), and, with `--git-push`, a remote that is not set. Nothing is created or written when a check fails. Everything in the output directory except `.mysqldance.lock` goes into the generation, and a file the tool wrote that an ignore rule (`.gitignore`, `core.excludesFile`) would leave out is an error, not a silent gap in the backup.

**What is recorded.** After the dump is in place, the tool stages the directory and makes a commit with `git commit-tree` on the branch `daily/YYYY-MM-DD`, where the date is the start of the run in UTC (a run that crosses midnight stays on the day it began). Every generation branch starts from one fixed empty commit (hash `c684cbfa6f56efe977b595a49607810dfca4bf9c` in every repository), not from the day before, so a branch can be deleted later and `git gc` removes what only it held. A new day always gets a branch, even if the files did not change (a day is a generation). A second run on the same day adds a commit to the same branch, and adds none if the files are the same. Hooks and signing do not apply (`git commit-tree` does not run them), so an unattended run cannot stop on a prompt. The message is `--git-message`.

The tool keeps its own settings out of the files: `.mysqldance.lock` is in `.git/info/exclude`, and `* -text` (no line-ending conversion) in `.git/info/attributes`, and `core.autocrlf` is `false`. A generation therefore holds the dump files only, and can be used as is for `/docker-entrypoint-initdb.d`. After recording, the tool runs `git reflog expire --expire=now --all` and `git gc --aggressive --prune=now`, because commits alone leave every changed file whole in the repository and `gc --auto` does not run for such a repository. **The reflog of every ref of this repository is dropped**; the branches and tags of the user are not moved or deleted. With `--file-mode` set, `.git` is limited to the same classes: git keeps its own copies of the files, and without this they would follow the umask and be more readable than the files you protected. The owner keeps full access, and a class that may read the files may enter the directory, so `0400` and `0600` give `.git` mode `0700`, `0640` gives `0750`, and `0644` gives `0755`. A class that cannot read the files gets nothing, whatever its other bits are (`0610` gives `0700`). The directory is only ever made stricter, never wider than it was. With the default `--file-mode`, git's own permissions apply.

**Reading generations.** The generations have no parent in common but the empty commit, so `git log -p` shows every file of a generation as new, and `git blame` does not cross generations. To see what changed between two days, name both branches:

```sh
git diff daily/2026-11-27 daily/2026-11-28          # changed lines only
git diff --stat daily/2026-11-27 daily/2026-11-28
git show daily/2026-11-27:app.10-data.users.sql     # a file of an earlier day
git clone --branch daily/2026-11-27 --depth 1 REPO DIR   # a generation, ready for docker-entrypoint-initdb.d
```

**`--git-push`.** After recording, the tool pushes every `daily/` branch that the remote lacks or has at another commit, without force: a remote branch that is not an ancestor of the local one is an error, and nothing is overwritten. A failed push leaves the local generations whole, and the next run sends them. Use one machine to write to a remote. The tool does not run `git gc` on the remote and cannot make it: a git server keeps unreachable objects for its own time (two weeks by default), and a hosting service also keeps forks, caches and pull request refs, so deleting a generation is not a way to erase personal data. Mask the values (`--mask-rules`) instead.

**Old generations.** Stage 1 never deletes a generation. To drop one, delete its branch and collect the garbage: `git branch -D daily/2026-11-01` and `git reflog expire --expire=now --all && git gc --prune=now`, then `git push REMOTE --delete daily/2026-11-01`.

**Cost of `gc`.** `git gc --aggressive` runs after every generation and works out every delta again (window 250, depth 50). Its time grows with the size of the output and with the number of generations, and stage 1 deletes none, so it keeps growing. It took about 5 seconds for 14 generations of a 17 MiB file, and it was measured only that small. For outputs of hundreds of megabytes, watch the time and the memory of the run (git's `pack.windowMemory` limits the memory of the window).

**Limits.** A file over 100 MB is refused by GitHub; `core.bigFileThreshold` (512 MB by default) turns delta compression off above it. If the part numbers of a split table (`--rows-per-file`) shift, git finds fewer deltas. git remembers only the executable bit, so `--file-mode` is not kept in a generation. For differences between backups only, a tool such as restic or borg is sturdier; git is chosen here for readable diffs and for a generation that restores as is.

## Re-dumping and removing stale files

Re-dumping into the same output directory replaces **each dumped database's files** (`<db>.00-schema.sql`, `<db>.10-data.*.sql`, `<db>.15-routines.sql`, `<db>.17-views.sql`, `<db>.20-triggers.sql`, `<db>.25-events.sql` and, for `--target postgres`, `<db>.90-constraints.sql`) once every database has been written, and deletes the files of that database from last time that were not written again. Data files of tables that existed last time but are gone now, or that are now left out with `--exclude-table`, therefore do not remain. Files of other databases and unrelated files such as `README.txt` are left alone. New files are always created fresh under temporary names (existing paths are never followed).

A table hidden from the dump account by missing privileges is indistinguishable from a dropped table. If a table that was visible last time becomes invisible after a privilege change, its data file is deleted as stale and is not part of the new output. Always dump with an account that has the same privileges.

### Failure handling

A run has two phases. Databases are processed one at a time, in the order given, and every file is written under a temporary name (`.mysqldance-NNNN.tmp` in the output directory; not `*.sql`, so `docker-entrypoint-initdb.d` ignores it). The sort of a table without a key also uses temporary files there (`.mysqldance-sort-NNNN.tmp`); they are never renamed into place, and a failed run removes them like the others. Only when every database has been written does the run **commit**: it renames the temporary files into place (each rename replaces the old file atomically) and deletes the files from last time that were not written again.

- **Failure before anything is read** (a bad connection or TLS setting, a database that does not exist, a system database, a masking rule that is wrong or does not fit its column, a salt that is missing or invalid; any one of several databases): the output directory is not touched at all. It is not created if missing, and leftover temporary files from an earlier killed run are not swept.
- **Failure before the commit** (a case-only collision, an entry with one of the database's file names that is not a regular file such as a symlink or directory, a read error, two rows that a masking rule made equal on a unique index, a lost connection, a write error, Ctrl-C (`SIGINT`), `SIGTERM` as sent by `docker stop` and `kill`, and so on): nothing at a final path changes, whichever database fails. The previous dump stays complete, and the temporary files are removed.
- **Failure during the commit** (a rename or delete error): the output directory can hold a mix of new and old files. File systems have no atomic update of several files, so this window cannot be closed; it is only as long as the renames take. Re-run the dump, or, if the output directory is under Git, restore the previous state from Git.
- **A second signal** (a second Ctrl-C or `SIGTERM` while the run is cleaning up) is not caught: it terminates the process at once, as `SIGKILL` would, so the next run sweeps any leftover temporary files.
- **Killed processes** (`SIGKILL`, power loss): the process cannot clean up. Temporary files may remain, and the next run deletes them before it starts. Only if the kill lands in the commit window is the output a mix as described above.
- **`--strict-rules` and a rule that matched no row**: the one case where the exit code is 1 and the dump is complete. The check runs after the commit, so the files are in place, the stale ones are gone and the new dump is whole (the rules that did match have masked their rows); the previous dump is replaced as in a successful run. A run that failed in any of the cases above reports its own error and does not run the check.

- **With `--git-commit`** (see [Git generations](#git-generations)): a failed check before anything is read (not a repository of its own, a rebase in progress, no `user.name`, and so on) leaves the output directory untouched, as above; the record is `git preflight failed` (the reason in the `error` attribute), not `dump failed`, since no dump was started. A dump that fails is not recorded, and git is not run. A run that fails `--strict-rules` has a complete dump but is not recorded either (the log says `git generation skipped`). When the dump is in place but the git step fails (staging, the commit, `gc`, an ignored file, or `--git-push`), the files stay as they are, the exit code is 1 and the record is `git generation failed` (with `dump=complete and in place`), not `dump failed`. Nothing is kept between runs, so the next run goes on from where git is: it records the day and pushes what the remote lacks. Ctrl-C and `SIGTERM` interrupt git, which removes its lock files; after `SIGKILL` a `.git/index.lock` may remain, and the next run stops at its checks and names it (a leftover `.git/refs/heads/daily/....lock` makes the git step fail with git's own message instead): remove the file once no git process is running. A failure during the commit of the files (above) is not recorded; restore the previous files with `git restore .` in the output directory, or re-run the dump.

In all cases the exit code is 1. On exit, the snapshot transaction is rolled back with a 5-second limit; if the server does not answer in time, the connection is closed instead, which ends the transaction on the server.

With `--jobs` above 1 this holds for every connection: on any failure and on Ctrl-C or `SIGTERM`, all reading connections and the one holding the lock are closed, so no transaction and no global read lock is left on the server. The running tables are told to stop, and no new table is started after the first failure. When several tables fail, the error reported is that of one of the failing tables (which one can depend on timing, since the first failure stops the others), never the cancel that stopped them.

Because the old files stay until the commit, the output directory needs room for the old and the new dump at the same time. Temporary files are synced to disk before the renames, so a crash does not leave empty files in place of the previous dump.
**Two dumps into the same output directory at once are refused.** After the settings and the databases are checked, and the directory is created if missing, a run takes an exclusive lock on `.mysqldance.lock` in the output directory, before it touches any other file there. If another run holds it, the run does not wait: it fails with `output directory is in use by another mysqldance run; wait for it to finish` and exit code 1, and the files in the directory (temporary files included) stay as they are. The lock is released when the run ends, however it ends, and the OS drops it if the process is killed, so a leftover `.mysqldance.lock` never blocks the next run. The file is never deleted and is not `*.sql`, so `docker-entrypoint-initdb.d` ignores it. If the output directory is under Git, add `.mysqldance.lock` to its `.gitignore` (with `--git-commit` the tool puts it in `.git/info/exclude` itself). The lock is an advisory lock (`flock` on Unix, `LockFileEx` on Windows): on a file system where these locks do not work (some NFS setups), the run either is not protected or fails with the error of the lock call (for example "no locks available"), so do not share an output directory between hosts. A directory that cannot be written to fails when the lock file cannot be created.

## Security

A dump contains the table data itself, which may include personal information or credentials. As with `mysqldump > file`, files are created with permissions that follow your umask (directories are 0755), so protect the output location with the umask, directory permissions, encrypted storage and so on. `--file-mode` and `--dir-mode` set the permissions explicitly (for example `--file-mode 0600 --dir-mode 0700`); the defaults are unchanged so that the output stays readable for `docker-entrypoint-initdb.d`. Before committing to a shared Git repository, confirm the data is fine to publish. Note too that overly restrictive permissions can make the files unreadable to the `mysql` user inside the container when used as `docker-entrypoint-initdb.d`.

## Limitations (out of scope for the MVP)

- Source servers other than MySQL 5.6 and later and MariaDB (MySQL 5.5 and earlier; see [Compatibility](#compatibility)), and output for DBMSs other than MySQL, SQLite and PostgreSQL. Parallel reading is per table (`--jobs`); one table is never read on several connections.
- Tables without a key are sorted, not streamed (so is a table whose primary key, or NOT NULL unique key that orders the rows, a masking rule transforms: its rows are sorted by the new key, with the same external sort, and its collision check runs before the first row is written). A table with a primary key or a NOT NULL unique key is read and written row by row, so its memory use does not grow with its size (a table of one million rows needs a few megabytes). A table without such a key is sorted by the byte order of each row's output string with an external sort: the rows are read into memory up to `--sort-memory` (64MiB by default), each full batch is sorted and written to a temporary file, and the batches are merged to write the table, so memory does not grow with the table either (a table of one million rows needs about the limit plus a few megabytes). The temporary files are in the output directory, named `.mysqldance-sort-NNNN.tmp`, with the same permission as the output files (`--file-mode`), and each is deleted as soon as it has been merged; they need disk space of about the size of the table's rows as text, plus a second copy while a very large table (over 64 batches) is merged in passes. The output is the same, byte for byte, as when the rows are sorted in memory. All the rows are still read before the first is written, and sorting takes time, so a table without a key is slower than one with a key; with `--jobs N`, N tables are sorted at once.
- Users and privileges. (Triggers, stored routines and events are dumped for `--target mysql` only.)
- **No order between databases.** Views are ordered by their dependencies within one database only. A view that reads a table or a view of another database (`CREATE VIEW v AS SELECT ... FROM other.t`) restores only if `other` exists when its `CREATE VIEW` runs, and the files of several databases run in file name order, so `CREATE VIEW` (in this database's `<db>.17-views.sql`) fails with `Unknown database` (or `Table ... doesn't exist`) when `other`'s files sort after this database's. Checked on MySQL 8.0 and 8.4. The dump does not reorder anything: it logs a `WARN` for each such view (`view `v` reads database `other`: it must be restored before this one ...`), whatever the order of the files, since it cannot know where the files are restored. Restore the other database first, by loading its files by hand before the rest (the file name order follows the database names, and the dump order of the databases does not change it). The system schemas (`mysql`, `sys`, `information_schema`, `performance_schema`) are not reported. On servers without `VIEW_TABLE_USAGE` (MariaDB, MySQL 5.7 and 5.6) the databases are found by a text search of the view definition, so a table alias that has the name of another database also gets the warning.
- Flags must be placed before the database names.

## Development

```sh
task test                                   # unit tests (no MySQL needed; integration tests are skipped)
task test:integration                       # start MySQL 8.0 and 8.4 in Docker and run integration tests
task test:integration:mariadb               # the same against MariaDB 10.11 and 11.4 (not part of the line above)
task test:integration:mysql57               # the same against MySQL 5.7.44 (amd64 image, so slow to start on arm64; not part of the line above)
task test:integration:mysql56               # the same against MySQL 5.6.51 (amd64 image; restores into 8.4, then MariaDB 10.11; not part of the line above)
task test:integration HOST=host.docker.internal TESTFLAGS=-v   # when the Docker daemon is on another host
task lint                                   # golangci-lint
```

Integration tests run only when the `MYSQLDANCE_TEST_DSN` environment variable is set (for example `root:root@tcp(127.0.0.1:33061)/`).
The tests that restore a dump with the real `mysql` client (`TestMySQLRestoreWithClient`) also need `docker` and the `MYSQLDANCE_TEST_CONTAINER` environment variable, the name or ID of the container that runs the server of `MYSQLDANCE_TEST_DSN`. The test pipes each file to `docker exec -i <container> mysql`, and fails on any output on stderr. `task test:integration` sets the variable for MySQL 8.0 and 8.4 only; for the other servers (`:mariadb`, `:mysql57`, `:mysql56`) and without it the test is skipped. The tests that restore SQLite output need the `sqlite3` command.
CI (`.github/workflows/integration.yml`) runs them against MySQL 8.0 and 8.4 on every push and fails the job if they are skipped.

The `fix` and `update-deps` workflows are run by hand (`workflow_dispatch`). Each runs `go fix` or `go get -u`, then the unit tests, and opens a PR only if they pass. A PR created with the default `GITHUB_TOKEN` does not trigger the `branch` workflow, so CI does not start by itself. Before merging, run `branch` on the PR's branch (`chore/go-fix` or `chore/update-deps`) from the Actions tab, or with `gh workflow run branch.yml --ref chore/update-deps`, to run the integration tests as well.

### Other DBMSs for checking by hand

`task compat:up NAME=<name>` starts a container of a DBMS that `mysqldance` does not test automatically, and waits until the server answers. It is not part of `task test:integration`. The container is named `mysqldance-compat-<name>` (so it does not collide with `mysqldance-test`), and only the loopback address of the Docker host is published. `PORT`, `HOST` and `TIMEOUT` work as in `test:integration`; for a Docker daemon on another host, pass `HOST=host.docker.internal` (or set `MYSQLDANCE_TEST_HOST`). A `NAME` that is not in the table fails and lists the supported names. The image tags are pinned in the `COMPAT_*_IMAGE` variables at the top of `Taskfile.yml`; override one for a single run, for example `task compat:up NAME=tidb COMPAT_TIDB_IMAGE=pingcap/tidb:v8.1.0`.

```sh
task compat:up NAME=cockroach   # start and wait
task compat:down NAME=cockroach # remove the container
```

| `NAME` | Image (default) | Default host port | Connect with | Notes |
| --- | --- | --- | --- | --- |
| `tidb` | `pingcap/tidb:v8.5.7` | `33081` (container 4000) | any MySQL client or `mysqldance -h 127.0.0.1 -P 33081 -u root` (`root`, empty password) | `pingcap/tidb:latest` is v7.5.1, so the tag is pinned |
| `cockroach` | `cockroachdb/cockroach:v26.4.0` | `33082` (container 26257) | DSN `postgres://root@127.0.0.1:33082/defaultdb?sslmode=disable`, or `docker exec -i mysqldance-compat-cockroach ./cockroach sql --insecure` | started with `start-single-node --insecure` |
| `clickhouse` | `clickhouse/clickhouse-server:26.10` | `33083` (native protocol, container 9000) | `docker exec -i mysqldance-compat-clickhouse clickhouse-client --multiquery` | started with `CLICKHOUSE_SKIP_USER_SETUP=1`, so the passwordless `default` user can connect through the published port, and `--ulimit nofile=262144:262144` |
| `libsql` | `ghcr.io/tursodatabase/libsql-server:v0.24.33` | `33084` (HTTP, container 8080) | HTTP: `POST http://127.0.0.1:33084/v2/pipeline`, health check `GET /health` | no authentication |

### Sample data

To try `mysqldance` or look at diffs of its output, load a small sample database into a MySQL container:

```sh
task sample:up                  # start MySQL 8.4 on port 33071 and load scripts/sample/*.sql (VERSION=8.0 for 8.0; PORT=, NAME= also work)
MYSQL_PWD=root go run ./cmd/mysqldance -h 127.0.0.1 -P 33071 -u root -o ./dump sample_main sample_second サンプル
task sample:down                # remove the container
task sample:verify              # create the sample twice, dump both, and fail unless every file is byte for byte the same
```

The sample is plain SQL (`scripts/sample/`), with fixed values only (no `NOW()` or `RAND()`), so it is the same every time. It has three databases: `sample_main`, `sample_second` and `サンプル` (a non-ASCII name). `sample_main` holds strings with newlines, quotes, backslashes, NUL, Japanese and emoji; `BLOB`, `VARBINARY`, `BINARY` and `BIT`; a table without a key (with duplicate rows); a generated column and an `INVISIBLE` column; foreign keys, including a cycle; assorted date, decimal, `ENUM`, `SET` and `JSON` values; and two levels of views.

#### Big tables for measuring performance

```sh
task sample:big ROWS=1000000                   # MySQL 8.4 on port 33072, database sample_big
MYSQL_PWD=root go run ./cmd/mysqldance -h 127.0.0.1 -P 33072 -u root -o ./dump sample_big
task sample:down NAME=mysqldance-sample-big    # remove the container
```

The rows are generated on the server from the row number alone (no `NOW()` or `RAND()`), so the same variables always give the same data. `sample_big` has six tables, one per key type and row size: `int_*` (`BIGINT` primary key), `str_*` (`CHAR(32)` primary key, the MD5 of the row number, so not in insertion order) and `nokey_*` (no key), each as `*_short` (three small columns) and `*_large` (a short note and a `MEDIUMBLOB`). Variables:

| Variable | Default | Meaning |
| --- | --- | --- |
| `ROWS` | `100000` | Rows per table |
| `ROWSIZE` | `both` | `short`, `large` or `both` |
| `BLOB_BYTES` | `1024` | Size of the `BLOB` column of the `*_large` tables |
| `VERSION`, `PORT`, `NAME` | `8.4`, `33072`, `mysqldance-sample-big` | MySQL image tag, host port and container name |

Rough figures for `ROWS=1000000` on MySQL 8.4 in Docker (one machine; yours will differ):

| `ROWSIZE` | Time to create | Size in MySQL |
| --- | --- | --- |
| `short` | about 20 seconds | about 0.2 GB (3 tables) |
| `both` (`BLOB_BYTES=1024`) | about 4.5 minutes | about 4.2 GB (6 tables) |

A dump of the `both` case is larger than the data in MySQL, because `BLOB` values are written as hex (twice their size); expect roughly 6 GB (an estimate, not measured). Keep about 12 GB free for `ROWS=1000000` with both row sizes, or use `ROWSIZE=short`.

## License

mysqldance is released under the MIT License. See [LICENSE](LICENSE). The release archives and the container image include a copy of it.
