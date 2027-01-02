#!/usr/bin/env bash
# Checks that v2 and v3 build the same database, and read each other's.
#
#   PANMAIL_TEST_POSTGRES=postgres://user:pass@127.0.0.1:5432/postgres v3/scripts/schema-parity.sh
#
# The role must be able to create databases. It makes three and drops them:
#
#   1. v2's migrations on one database and v3's on another, then compares
#      `pg_dump --schema-only` of the two and their schema_migrations versions.
#   2. v3 on the database v2 migrated applies nothing, and v2 on the one v3
#      migrated applies nothing: either can be the first to start after an
#      upgrade or a rollback.
#   3. Four v3 processes started at once on an empty database: the advisory
#      lock lets one migrate and the others find nothing to do.
set -euo pipefail

url="${PANMAIL_TEST_POSTGRES:?set PANMAIL_TEST_POSTGRES to a PostgreSQL URL}"
here="$(cd "$(dirname "$0")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

base="${url%/*}"
suffix="$$"
v2db="panmail_parity_v2_$suffix"
v3db="panmail_parity_v3_$suffix"
racedb="panmail_parity_race_$suffix"

drop_all() {
  for db in "$v2db" "$v3db" "$racedb"; do
    psql "$url" -qc "DROP DATABASE IF EXISTS $db" >/dev/null 2>&1 || true
  done
}
trap 'drop_all; rm -rf "$work"' EXIT

for db in "$v2db" "$v3db" "$racedb"; do psql "$url" -qc "CREATE DATABASE $db"; done

# A v3 configuration file for a database, in v2's format, from the URL's parts.
config_for() {
  python3 -I - "$url" "$1" > "$work/$1.yaml" <<'PY'
import sys, urllib.parse
u = urllib.parse.urlparse(sys.argv[1])
def q(s): return "'" + s.replace("'", "''") + "'"
print("database:")
print("  type: postgres")
print("  host:", q(u.hostname or "127.0.0.1"))
print("  port:", u.port or 5432)
print("  user:", q(urllib.parse.unquote(u.username or "")))
print("  password:", q(urllib.parse.unquote(u.password or "")))
print("  dbname:", q(sys.argv[2]))
print("  ssl_mode: disable")
PY
  echo "$work/$1.yaml"
}

echo "building v3"
(cd "$here" && cargo build --release -q -p panmail)
v3="$here/target/release/panmail"

v2() { (cd "$here/fixtures/gen" && go run . migrate "$base/$1?sslmode=disable"); }

echo "1. v2 and v3 migrate empty databases"
v2 "$v2db"
"$v3" migrate --config "$(config_for "$v3db")"

dump() { pg_dump --schema-only --no-owner --no-privileges "$base/$1" | grep -v '^--' | grep -v '^$' | sed 's/^\\\(un\)\?restrict .*//' ; }
dump "$v2db" > "$work/v2.sql"
dump "$v3db" > "$work/v3.sql"
if ! diff -u "$work/v2.sql" "$work/v3.sql"; then
  echo "FAIL: the schemas differ" >&2; exit 1
fi
versions() { psql "$base/$1" -Atc "SELECT string_agg(version::text, ',' ORDER BY version) FROM schema_migrations"; }
if [ "$(versions "$v2db")" != "$(versions "$v3db")" ]; then
  echo "FAIL: recorded versions differ: v2 $(versions "$v2db"), v3 $(versions "$v3db")" >&2; exit 1
fi
echo "   same schema ($(wc -l < "$work/v2.sql") lines), same versions ($(versions "$v3db"))"

echo "2. each reads the other's database"
out="$("$v3" migrate --config "$(config_for "$v2db")" 2>&1)"
echo "$out" | grep -q "(0 migrations applied now" || { echo "FAIL: v3 re-applied on v2's database: $out" >&2; exit 1; }
before="$(versions "$v3db")"
v2 "$v3db"
[ "$(versions "$v3db")" = "$before" ] || { echo "FAIL: v2 re-applied on v3's database" >&2; exit 1; }
dump "$v3db" > "$work/v3-after-v2.sql"
diff -u "$work/v3.sql" "$work/v3-after-v2.sql" || { echo "FAIL: v2 changed v3's schema" >&2; exit 1; }
echo "   v3 applied nothing on v2's database, v2 nothing on v3's"

echo "3. four v3 gateways migrate one database at once"
cfg="$(config_for "$racedb")"
for i in 1 2 3 4; do "$v3" migrate --config "$cfg" > "$work/race$i.log" 2>&1 & done
wait
applied="$(grep -ho '([0-9]* migrations applied now' "$work"/race*.log | grep -v '(0 ' | wc -l)"
[ "$applied" = 1 ] || { echo "FAIL: $applied processes applied migrations" >&2; cat "$work"/race*.log >&2; exit 1; }
dump "$racedb" > "$work/race.sql"
diff -u "$work/v2.sql" "$work/race.sql" || { echo "FAIL: the raced schema differs" >&2; exit 1; }
echo "   one migrated, three found nothing to do, same schema"

echo "OK"
