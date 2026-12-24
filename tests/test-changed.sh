#!/usr/bin/env bash
# Smart change-based test runner (invoked by `make test` and CI PR jobs).
# Usage:
#   make test [PLAN=1] [BASE=main] [RACE=0|1] [E2E=0|1] [JOBS=N]
#   bash tests/test-changed.sh [--plan] [--base REF | --range A...B]
#                              [--only docs,infra,go,first-run,web,e2e]
#                              [--ci-go-checks] [--ci-web-build]
set -euo pipefail
shopt -s lastpipe
cd -P "$(dirname "$0")/.."
unset PKG RUN

plan_only=false
if [[ ${PLAN:-} == 1 ]]; then
	plan_only=true
elif [[ -n ${PLAN:-} && ${PLAN:-} != 0 ]]; then
	echo 'PLAN must be 1, 0 or empty' >&2
	exit 2
fi

race_opt=${RACE:-auto}
case $race_opt in
	''|auto) race_opt=auto ;;
	0|1) ;;
	*) echo 'RACE must be 1, 0, auto or empty' >&2; exit 2 ;;
esac

e2e_opt=${E2E:-auto}
case $e2e_opt in
	''|auto) e2e_opt=auto ;;
	0|1) ;;
	*) echo 'E2E must be 1, 0, auto or empty' >&2; exit 2 ;;
esac

base_ref=${BASE:-}
git_range=''
only_csv=''
ci_go_checks=false
ci_web_build=false

while (( $# )); do
	case $1 in
		--plan) plan_only=true; shift ;;
		--base) [[ $# -ge 2 ]] || { echo '--base requires a ref' >&2; exit 2; }; base_ref=$2; shift 2 ;;
		--range) [[ $# -ge 2 ]] || { echo '--range requires a git range' >&2; exit 2; }; git_range=$2; shift 2 ;;
		--only) [[ $# -ge 2 ]] || { echo '--only requires a comma-separated scope list' >&2; exit 2; }; only_csv=$2; shift 2 ;;
		--ci-go-checks) ci_go_checks=true; shift ;;
		--ci-web-build) ci_web_build=true; shift ;;
		*) echo "unknown option: $1" >&2; exit 2 ;;
	esac
done

want_scope() {
	[[ -z $only_csv || ",$only_csv," == *",$1,"* ]]
}

planner_args=(--race "$race_opt" --e2e "$e2e_opt")
if ! want_scope go; then
	planner_args+=(--no-go-list)
fi
if [[ -n $git_range ]]; then
	planner_args+=(--range "$git_range")
elif [[ -n $base_ref ]]; then
	planner_args+=(--base "$base_ref")
fi

# Always use a real Python interpreter for planning even when tests stub python3 on PATH.
plan_py=${MOGU_PLAN_PYTHON:-python3}

if $plan_only; then
	exec "$plan_py" -B -I tests/test-plan.py "${planner_args[@]}" --format text
fi

plan_json=$("$plan_py" -B -I tests/test-plan.py "${planner_args[@]}" --format json)
"$plan_py" -B -I -c '
import importlib.util, json, sys
spec = importlib.util.spec_from_file_location("test_plan", "tests/test-plan.py")
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
print(mod.format_text(json.load(sys.stdin)))
' <<<"$plan_json"

eval "$("$plan_py" -B -I -c '
import json, shlex, sys
p = json.load(sys.stdin)
def emit(name, val):
    if isinstance(val, bool):
        print(f"{name}={'\''true'\'' if val else '\''false'\''}")
    elif isinstance(val, list):
        print(f"{name}=(" + " ".join(shlex.quote(str(x)) for x in val) + ")")
    else:
        print(f"{name}={shlex.quote(str(val))}")

emit("plan_empty", p["empty"])
emit("run_docs", p["docs"]["run"])
emit("run_infra", p["infra"]["run"])
emit("run_first_run", p["first_run"]["run"])
emit("run_go", p["go"]["run"])
emit("go_full", p["go"]["full"])
emit("go_mode", p["go"]["mode"])
emit("go_focused_pkgs", [f["pkg"] for f in p["go"]["focused"]])
emit("go_focused_pats", [f["pattern"] for f in p["go"]["focused"]])
emit("go_whole_pkgs", [x["pkg"] for x in p["go"]["packages"]])
emit("go_gofmt_files", p["go"]["gofmt_files"])
emit("go_vet_pkgs", p["go"]["vet_pkgs"])
emit("run_web", p["web"]["run"])
emit("web_mode", p["web"]["mode"])
emit("web_related_files", p["web"]["related_files"])
emit("web_test_files", p["web"]["test_files"])
emit("web_typecheck", p["web"]["typecheck"])
emit("web_build", p["web"]["build"])
emit("run_e2e", p["e2e"]["run"])
emit("e2e_all", p["e2e"]["all"])
emit("e2e_specs", p["e2e"]["specs"])
' <<<"$plan_json")"

if $plan_empty; then
	exit 0
fi

status=0

if $run_docs && want_scope docs && [[ -f tests/check-docs.py ]]; then
	echo '==> Docs: python3 tests/check-docs.py'
	python3 tests/check-docs.py || status=$?
fi

if $run_infra && want_scope infra && [[ -f tests/test-infra.sh ]]; then
	echo '==> Infra: bash tests/test-infra.sh'
	bash tests/test-infra.sh || status=$?
fi

if $run_go && want_scope go; then
	if $ci_go_checks; then
		if ((${#go_gofmt_files[@]})); then
			echo "==> Go fmt: gofmt -l (${#go_gofmt_files[@]} file(s))"
			unfmt=$(gofmt -l "${go_gofmt_files[@]}") || status=$?
			if [[ -n $unfmt ]]; then
				printf 'Unformatted Go files:\n%s\n' "$unfmt" >&2
				status=1
			fi
		fi
		if ((${#go_vet_pkgs[@]})); then
			echo "==> Go vet: go vet ${go_vet_pkgs[*]}"
			go vet "${go_vet_pkgs[@]}" || status=$?
		fi
	fi

	if $go_full; then
		echo "==> Go ($go_mode): ./..."
		bash tests/go-test.sh "$go_mode" || status=$?
	else
		fallback_pkgs=()
		for i in "${!go_focused_pkgs[@]}"; do
			pkg=${go_focused_pkgs[i]}
			pat=${go_focused_pats[i]}
			echo "==> Go ($go_mode, focused): $pkg -run '$pat'"
			markers=''
			if RUN=$pat bash tests/go-test.sh "$go_mode" "$pkg" |
				while IFS= read -r line || [[ -n $line ]]; do
					printf '%s\n' "$line"
					if [[ $line == *'[no test'* ]]; then markers+="$line"$'\n'; fi
				done; then
				while read -r result _ details; do
					if [[ $result == '?' && $details == '[no test files]' ]]; then
						echo "Go: no buildable tests in $pkg; check build constraints." >&2
						status=1
					elif [[ $result == ok && $details == *'[no tests to run]'* ]]; then
						echo "Go: no matching tests in $pkg; running the whole package."
						fallback_pkgs+=("$pkg")
					fi
				done <<<"$markers"
			else
				status=$?
			fi
		done
		if ((${#fallback_pkgs[@]})); then
			go_whole_pkgs+=("${fallback_pkgs[@]}")
		fi
		if ((${#go_whole_pkgs[@]})); then
			echo "==> Go ($go_mode): ${go_whole_pkgs[*]}"
			bash tests/go-test.sh "$go_mode" "${go_whole_pkgs[@]}" || status=$?
		fi
	fi
fi

if $run_first_run && want_scope first-run && [[ -f tests/first-run.sh ]]; then
	echo '==> First-run: bash tests/first-run.sh'
	bash tests/first-run.sh || status=$?
fi

if $run_web && want_scope web; then
	if [[ ! -d web/node_modules ]]; then
		echo 'Web: web/node_modules is missing; run (cd web && npm ci) first.' >&2
		status=1
	else
		(
			cd web
			if [[ $web_mode == all ]]; then
				echo '==> Web: npm test'
				npm test
			elif [[ $web_mode == related ]]; then
				echo "==> Web (related): vitest related --run ${web_related_files[*]}"
				out=$(node_modules/.bin/vitest related --run "${web_related_files[@]}" 2>&1) || {
					rc=$?
					printf '%s\n' "$out" >&2
					exit "$rc"
				}
				printf '%s\n' "$out"
				if [[ $out == *'No affected test files found'* || $out == *'No test files found'* ]]; then
					echo '==> Web: no related tests matched; running full npm test'
					npm test
				elif ((${#web_test_files[@]})); then
					echo "==> Web (guards/tests): npm test -- ${web_test_files[*]}"
					npm test -- "${web_test_files[@]}"
				fi
			elif [[ $web_mode == files ]] && ((${#web_test_files[@]})); then
				echo "==> Web: npm test -- ${web_test_files[*]}"
				npm test -- "${web_test_files[@]}"
			fi
			if $ci_web_build && $web_build; then
				echo '==> Web: npm run build'
				npm run build
			elif $web_typecheck; then
				echo '==> Web: npm run typecheck'
				npm run typecheck
			fi
		) || status=$?
	fi
fi

if $run_e2e && want_scope e2e; then
	if [[ ! -d web/node_modules ]]; then
		echo 'Web E2E: web/node_modules is missing; run (cd web && npm ci) first.' >&2
		status=1
	elif $e2e_all; then
		echo '==> Web E2E: all specs'
		(cd web && MOGU_E2E_SHOTS=0 npm run e2e) || status=$?
	elif ((${#e2e_specs[@]})); then
		isolated=() shared=()
		for spec in "${e2e_specs[@]}"; do
			case ${spec##*/} in
				context.spec.mjs | codex-live.spec.mjs | multi-backend.spec.mjs) isolated+=("$spec") ;;
				*) shared+=("$spec") ;;
			esac
		done
		for spec in "${isolated[@]}"; do
			echo "==> Web E2E: $spec"
			(cd web && MOGU_E2E_SHOTS=0 npm run e2e -- "$spec") || status=$?
		done
		if ((${#shared[@]})); then
			echo "==> Web E2E: ${shared[*]}"
			(cd web && MOGU_E2E_SHOTS=0 npm run e2e -- "${shared[@]}") || status=$?
		fi
	fi
fi

exit "$status"
