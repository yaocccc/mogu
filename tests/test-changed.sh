#!/usr/bin/env bash
# Smart change-based test runner (invoked by `make test` and CI PR jobs).
# Usage:
#   make test [PLAN=1] [BASE=main] [RACE=0|1] [E2E=0|1] [JOBS=N] [NOCACHE=1]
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

plan_shell=$("$plan_py" -B -I tests/test-plan.py "${planner_args[@]}" --format shell)
eval "$plan_shell"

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
	go_vet_flag=''
	# Fast local gofmt check on changed Go files catches formatting issues before CI.
	if ((${#go_gofmt_files[@]})) && command -v gofmt >/dev/null; then
		echo "==> Go fmt: gofmt -l (${#go_gofmt_files[@]} file(s))"
		unfmt=$(gofmt -l "${go_gofmt_files[@]}") || status=$?
		if [[ -n $unfmt ]]; then
			printf 'Unformatted Go files:\n%s\n' "$unfmt" >&2
			status=1
		fi
	fi
	if $ci_go_checks && ((${#go_vet_pkgs[@]})); then
		echo "==> Go vet: go vet ${go_vet_pkgs[*]}"
		if go vet "${go_vet_pkgs[@]}"; then
			go_vet_flag=off
		else
			status=$?
		fi
	fi

	if $go_full; then
		echo "==> Go ($go_mode): ./..."
		MOGU_GO_VET="$go_vet_flag" bash tests/go-test.sh "$go_mode" || status=$?
	else
		if ((${#go_std_cache_pkgs[@]})); then
			echo "==> Go (test, cached-ok): ${go_std_cache_pkgs[*]}"
			MOGU_GO_VET="$go_vet_flag" MOGU_TEST_CACHE=1 bash tests/go-test.sh test "${go_std_cache_pkgs[@]}" || status=$?
		fi
		if ((${#go_std_whole_pkgs[@]})); then
			echo "==> Go (test): ${go_std_whole_pkgs[*]}"
			MOGU_GO_VET="$go_vet_flag" bash tests/go-test.sh test "${go_std_whole_pkgs[@]}" || status=$?
		fi
		for i in "${!go_std_focused_pkgs[@]}"; do
			pkg=${go_std_focused_pkgs[i]}
			pat=${go_std_focused_pats[i]}
			echo "==> Go (test, focused): $pkg -run $pat"
			MOGU_GO_VET="$go_vet_flag" RUN="$pat" bash tests/go-test.sh test "$pkg" || status=$?
		done
		if ((${#go_race_whole_pkgs[@]})); then
			echo "==> Go (test-race): ${go_race_whole_pkgs[*]}"
			MOGU_GO_VET="$go_vet_flag" bash tests/go-test.sh test-race "${go_race_whole_pkgs[@]}" || status=$?
		fi
		for i in "${!go_race_focused_pkgs[@]}"; do
			pkg=${go_race_focused_pkgs[i]}
			pat=${go_race_focused_pats[i]}
			echo "==> Go (test-race, focused): $pkg -run $pat"
			MOGU_GO_VET="$go_vet_flag" RUN="$pat" bash tests/go-test.sh test-race "$pkg" || status=$?
		done
	fi
fi

if $run_first_run && want_scope first-run && [[ -f tests/first-run.sh ]]; then
	echo '==> First-run: bash tests/first-run.sh'
	bash tests/first-run.sh || status=$?
fi

built_web_dist=''
if $run_web && want_scope web; then
	if [[ ! -d web/node_modules ]]; then
		echo 'Web: web/node_modules is missing; run (cd web && npm ci) first.' >&2
		status=1
	else
		(
			cd web
			boundary_env=''
			if ((${#web_boundary_files[@]})); then
				boundary_env=$(printf '%s\n' "${web_boundary_files[@]}")
			fi
			if [[ $web_mode == all ]]; then
				echo '==> Web: npm test'
				npm test
			elif [[ $web_mode == related ]]; then
				if [[ -f scripts/vitest-changed.mjs ]]; then
					vc_args=(--related "${web_related_files[@]}")
					if ((${#web_test_files[@]})); then
						vc_args+=(--extra "${web_test_files[@]}")
					fi
					echo "==> Web (single-boot): node scripts/vitest-changed.mjs ${vc_args[*]}"
					if [[ -n $boundary_env ]]; then
						MOGU_BOUNDARY_FILES="$boundary_env" node scripts/vitest-changed.mjs "${vc_args[@]}"
					else
						node scripts/vitest-changed.mjs "${vc_args[@]}"
					fi
				else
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
						if [[ -n $boundary_env ]]; then
							MOGU_BOUNDARY_FILES="$boundary_env" npm test -- "${web_test_files[@]}"
						else
							npm test -- "${web_test_files[@]}"
						fi
					fi
				fi
			elif [[ $web_mode == files ]] && ((${#web_test_files[@]})); then
				echo "==> Web: npm test -- ${web_test_files[*]}"
				if [[ -n $boundary_env ]]; then
					MOGU_BOUNDARY_FILES="$boundary_env" npm test -- "${web_test_files[@]}"
				else
					npm test -- "${web_test_files[@]}"
				fi
			fi
			if $ci_web_build && $web_build; then
				echo '==> Web: npm run build'
				npm run build
			elif $web_typecheck; then
				echo '==> Web: npm run typecheck'
				npm run typecheck
			fi
		) || status=$?
		if $ci_web_build && $web_build && [[ -f web/dist/index.html ]]; then
			built_web_dist="$PWD/web/dist"
		fi
	fi
fi

if $run_e2e && want_scope e2e; then
	if [[ ! -d web/node_modules ]]; then
		echo 'Web E2E: web/node_modules is missing; run (cd web && npm ci) first.' >&2
		status=1
	elif $e2e_all; then
		echo '==> Web E2E: all specs'
		(cd web && MOGU_E2E_SHOTS=0 MOGU_PREBUILT_WEB_DIST="${built_web_dist:-${MOGU_PREBUILT_WEB_DIST:-}}" npm run e2e) || status=$?
	elif ((${#e2e_specs[@]})); then
		echo "==> Web E2E: ${e2e_specs[*]}"
		(cd web && MOGU_E2E_SHOTS=0 MOGU_PREBUILT_WEB_DIST="${built_web_dist:-${MOGU_PREBUILT_WEB_DIST:-}}" npm run e2e -- "${e2e_specs[@]}") || status=$?
	fi
fi

exit "$status"
