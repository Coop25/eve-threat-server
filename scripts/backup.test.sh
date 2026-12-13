#!/bin/sh
# Tests the backup sidecar's script from docker-compose.yml with a fake
# pg_dump and sleep: sh scripts/backup.test.sh
set -u
root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# The script sits between two marker lines in a YAML block; drop its indent
# and undo compose's $$ escaping.
sed -n '/# backup-script-begin/,/# backup-script-end/p' "$root/docker-compose.yml" |
	sed -e 's/^        //' -e 's/\$\$/$/g' >"$work/backup.sh"
if ! grep -q pg_dump "$work/backup.sh"; then
	echo "FAIL: no backup script found in docker-compose.yml"
	exit 1
fi

mkdir -p "$work/bin"
# Fake pg_dump: writes to -f, fails when FAKE_PGDUMP_FAIL is set.
cat >"$work/bin/pg_dump" <<'EOF'
#!/bin/sh
while [ $# -gt 0 ]; do
	case "$1" in -f) out=$2; shift ;; esac
	shift
done
echo dump >"$out"
[ -z "${FAKE_PGDUMP_FAIL:-}" ]
EOF
# Fake sleep: ends the loop after the start-up run.
printf '#!/bin/sh\nexit 1\n' >"$work/bin/sleep"
chmod +x "$work/bin/pg_dump" "$work/bin/sleep"

# The postgres image's /bin/sh is dash: test with it when it is here.
shell=$(command -v dash || echo sh)
fails=0
fail() {
	echo "FAIL: $*"
	fails=$((fails + 1))
}

# run DIR [VAR=VALUE...]: runs the script once (on start) with backups in DIR.
run() {
	dir=$1
	shift
	env PATH="$work/bin:$PATH" BACKUP_DIR="$dir" ETS_BACKUP_HOUR=3 ETS_BACKUP_KEEP=7 ETS_BACKUP_ON_START=true "$@" \
		"$shell" "$work/backup.sh" >"$work/out.log" 2>&1
}

count() { ls "$1" | grep -c "$2" || true; }

# (a) one successful run: one dump, no partial file.
d="$work/a"
mkdir -p "$d"
run "$d"
[ "$(count "$d" '\.dump$')" = 1 ] || fail "a: want 1 dump, got: $(ls "$d")"
[ "$(count "$d" partial)" = 0 ] || fail "a: partial left: $(ls "$d")"

# (b) rotation keeps the newest 7.
d="$work/b"
mkdir -p "$d"
for i in 1 2 3 4 5 6 7 8 9; do : >"$d/ets-2026010${i}-030000.dump"; done
run "$d"
[ "$(count "$d" '\.dump$')" = 7 ] || fail "b: want 7 dumps, got: $(ls "$d")"
[ -e "$d/ets-20260101-030000.dump" ] && fail "b: oldest dump kept"
[ -e "$d/ets-20260102-030000.dump" ] && fail "b: second oldest dump kept"
[ -e "$d/ets-20260109-030000.dump" ] || fail "b: newest old dump removed"

# (c) a failed dump leaves nothing behind and rotates nothing; a stale
# partial file from an earlier crash is cleared.
d="$work/c"
mkdir -p "$d"
for i in 1 2 3 4 5 6 7; do : >"$d/ets-2026010${i}-030000.dump"; done
: >"$d/ets-20251231-030000.dump.partial"
run "$d" FAKE_PGDUMP_FAIL=1
[ "$(count "$d" '\.dump$')" = 7 ] || fail "c: want the 7 old dumps, got: $(ls "$d")"
[ "$(count "$d" partial)" = 0 ] || fail "c: partial left: $(ls "$d")"
grep -q "pg_dump failed" "$work/out.log" || fail "c: no failure logged: $(cat "$work/out.log")"

# (d) bad settings stop with a clear message.
d="$work/d"
mkdir -p "$d"
if run "$d" ETS_BACKUP_HOUR=24; then fail "d: hour 24 accepted"; fi
grep -q "ETS_BACKUP_HOUR must be 0-23" "$work/out.log" || fail "d: message: $(cat "$work/out.log")"
if run "$d" ETS_BACKUP_KEEP=0; then fail "d: keep 0 accepted"; fi
grep -q "ETS_BACKUP_KEEP must be" "$work/out.log" || fail "d: keep message: $(cat "$work/out.log")"
[ "$(count "$d" '\.dump$')" = 0 ] || fail "d: dumped despite bad settings"

# (e) zero-padded settings (review fix): 08 is a valid hour and keep, not
# an octal error after validation.
d="$work/e"
mkdir -p "$d"
for i in 1 2 3 4 5 6 7 8 9; do : >"$d/ets-2026010${i}-030000.dump"; done
run "$d" ETS_BACKUP_HOUR=08 ETS_BACKUP_KEEP=08
grep -q "next run in" "$work/out.log" || fail "e: did not reach the wait loop: $(cat "$work/out.log")"
[ "$(count "$d" '\.dump$')" = 8 ] || fail "e: want 8 dumps with keep 08, got: $(ls "$d")"

if [ "$fails" -gt 0 ]; then
	echo "$fails backup test(s) failed"
	exit 1
fi
echo "backup tests passed"
