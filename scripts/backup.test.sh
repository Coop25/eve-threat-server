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

mkdir -p "$work/bin" "$work/waitbin"
realsleep=$(command -v sleep)
# Fake pg_dump: writes to -f, fails when FAKE_PGDUMP_FAIL is set, hangs
# (with the partial file written) when FAKE_PGDUMP_HANG is set.
cat >"$work/bin/pg_dump" <<EOF
#!/bin/sh
while [ \$# -gt 0 ]; do
	case "\$1" in -f) out=\$2; shift ;; esac
	shift
done
echo dump >"\$out"
[ -n "\${FAKE_PGDUMP_HANG:-}" ] && exec "$realsleep" 30
[ -z "\${FAKE_PGDUMP_FAIL:-}" ]
EOF
cp "$work/bin/pg_dump" "$work/waitbin/pg_dump"
# A real wait, for the stop tests.
printf '#!/bin/sh\nexec "%s" "$@"\n' "$realsleep" >"$work/waitbin/sleep"
chmod +x "$work/waitbin/pg_dump" "$work/waitbin/sleep"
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

# (f) rotation counts only the dumps it writes: a hand-named dump is kept
# and takes no slot.
d="$work/f"
mkdir -p "$d"
for i in 1 2 3 4 5 6 7; do : >"$d/ets-2026010${i}-030000.dump"; done
: >"$d/ets-pre-upgrade.dump"
run "$d"
[ -e "$d/ets-pre-upgrade.dump" ] || fail "f: hand-named dump removed"
[ "$(ls "$d" | grep -cE '^ets-[0-9]{8}-[0-9]{6}\.dump$')" = 7 ] || fail "f: want 7 dated dumps, got: $(ls "$d")"
[ -e "$d/ets-20260101-030000.dump" ] && fail "f: oldest dated dump kept"

# (g) ETS_BACKUP_ON_START takes the same true values as the app's settings.
n=0
for v in TRUE True 1 t; do
	# Numbered, not named by value: g-TRUE and g-True are one folder on a
	# case-insensitive disk.
	n=$((n + 1))
	d="$work/g-$n"
	mkdir -p "$d"
	run "$d" ETS_BACKUP_ON_START="$v"
	[ "$(count "$d" '\.dump$')" = 1 ] || fail "g: ETS_BACKUP_ON_START=$v made no dump"
done
d="$work/g-false"
mkdir -p "$d"
run "$d" ETS_BACKUP_ON_START=FALSE
[ "$(count "$d" '\.dump$')" = 0 ] || fail "g: ETS_BACKUP_ON_START=FALSE made a dump"

# (h) a hung pg_dump times out: no partial left, older dumps kept, and the
# loop goes on to the next run. A bad timeout stops with a clear message.
d="$work/h"
mkdir -p "$d"
: >"$d/ets-20260101-030000.dump"
run "$d" FAKE_PGDUMP_HANG=1 ETS_BACKUP_TIMEOUT=1s
grep -q "pg_dump timed out" "$work/out.log" || fail "h: no timeout logged: $(cat "$work/out.log")"
grep -q "next run in" "$work/out.log" || fail "h: did not go on: $(cat "$work/out.log")"
[ "$(count "$d" partial)" = 0 ] || fail "h: partial left: $(ls "$d")"
[ -e "$d/ets-20260101-030000.dump" ] || fail "h: older dump removed"
if run "$d" ETS_BACKUP_TIMEOUT=soon; then fail "h: timeout 'soon' accepted"; fi
grep -q "ETS_BACKUP_TIMEOUT must be" "$work/out.log" || fail "h: timeout message: $(cat "$work/out.log")"

# stopped DIR WAITFOR [VAR=VALUE...]: starts the script with real waits,
# sends SIGTERM once WAITFOR shows up (in the log or as a file name), and
# sets stop_status to how it ended, or "timeout" if not within 5 seconds.
stopped() {
	dir=$1 waitfor=$2
	shift 2
	env PATH="$work/waitbin:$PATH" BACKUP_DIR="$dir" ETS_BACKUP_HOUR=3 ETS_BACKUP_KEEP=7 "$@" \
		"$shell" "$work/backup.sh" >"$work/out.log" 2>&1 &
	pid=$!
	i=0
	until grep -q "$waitfor" "$work/out.log" 2>/dev/null || ls "$dir" | grep -q "$waitfor"; do
		i=$((i + 1))
		[ "$i" -gt 50 ] && break
		"$realsleep" 0.1
	done
	kill -TERM "$pid"
	i=0
	while kill -0 "$pid" 2>/dev/null; do
		i=$((i + 1))
		if [ "$i" -gt 50 ]; then
			kill -KILL "$pid"
			stop_status=timeout
			return
		fi
		"$realsleep" 0.1
	done
	wait "$pid"
	stop_status=$?
}

# (i) SIGTERM while waiting for the next run stops at once, cleanly.
d="$work/i"
mkdir -p "$d"
stopped "$d" "next run in" ETS_BACKUP_ON_START=false
[ "$stop_status" = 0 ] || fail "i: SIGTERM while waiting: status $stop_status, log: $(cat "$work/out.log")"

# (j) SIGTERM during a dump stops it and leaves no partial file.
d="$work/j"
mkdir -p "$d"
stopped "$d" partial ETS_BACKUP_ON_START=true FAKE_PGDUMP_HANG=1
[ "$stop_status" = 0 ] || fail "j: SIGTERM during a dump: status $stop_status, log: $(cat "$work/out.log")"
"$realsleep" 0.3
[ "$(count "$d" partial)" = 0 ] || fail "j: partial left: $(ls "$d")"

if [ "$fails" -gt 0 ]; then
	echo "$fails backup test(s) failed"
	exit 1
fi
echo "backup tests passed"
