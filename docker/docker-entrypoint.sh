#!/usr/bin/env bash
# Environment and init-file conventions are adapted from docker-library/postgres.
# See LICENSE.postgres-entrypoint for the upstream license.
set -euo pipefail

die() {
	printf 'Error: %s\n' "$*" >&2
	exit 1
}

file_env() {
	local name=$1 file_name=${1}_FILE value=${2:-}
	if [[ -n ${!name:-} && -n ${!file_name:-} ]]; then
		printf 'error: both %s and %s are set (but are exclusive)\n' "$name" "$file_name" >&2
		exit 1
	fi
	if [[ -n ${!name:-} ]]; then
		value=${!name}
	elif [[ -n ${!file_name:-} ]]; then
		value=$(cat -- "${!file_name}") || die "cannot read $file_name"
	fi
	export "$name=$value"
	unset "$file_name"
}

check_bootstrap_password() {
	if [[ -z $POSTGRES_PASSWORD && $POSTGRES_HOST_AUTH_METHOD != trust ]]; then
		cat >&2 <<'MESSAGE'
Error: Database is uninitialized and superuser password is not specified.
       You must specify POSTGRES_PASSWORD to a non-empty value for the
       superuser. For example, "-e POSTGRES_PASSWORD=password" on "docker run".

       You may also use "POSTGRES_HOST_AUTH_METHOD=trust" to allow all
       connections without a password. This is *not* recommended.

       See PostgreSQL documentation about "trust":
       https://www.postgresql.org/docs/current/auth-trust.html
MESSAGE
		exit 1
	fi
	if [[ $POSTGRES_HOST_AUTH_METHOD == trust ]]; then
		cat >&2 <<'MESSAGE'
********************************************************************************
WARNING: POSTGRES_HOST_AUTH_METHOD has been set to "trust". This will allow
         anyone with access to the Postgres port to access your database without
         a password, even if POSTGRES_PASSWORD is set. See PostgreSQL
         documentation about "trust":
         https://www.postgresql.org/docs/current/auth-trust.html
         In Docker's default configuration, this is effectively any other
         container on the same system.

         It is not recommended to use POSTGRES_HOST_AUTH_METHOD=trust. Replace
         it with "-e POSTGRES_PASSWORD=password" instead to set a password in
         "docker run".
********************************************************************************
MESSAGE
	fi
}

# The supported initdb arguments take single words. Recognize surrounding
# quotes without interpreting shell commands or performing expansions.
unquote_argument() {
	local value=$1
	case $value in
		\"*\"|\'*\') value=${value:1:-1} ;;
	esac
	printf '%s' "$value"
}

parse_init_args() {
	local -a args=()
	local option token value
	IFS=$' \t\n' read -r -d '' -a args <<< "$POSTGRES_INITDB_ARGS" || :
	set -- "${args[@]}"
	while (( $# )); do
		token=$(unquote_argument "$1")
		shift
		case $token in
			-E?*) token="-E=${token:2}" ;;
			-A?*) token="-A=${token:2}" ;;
		esac
		option=${token%%=*}
		case $option in
			-E|--encoding|-A|--auth|--auth-local|--auth-host|--locale|--lc-collate|--lc-ctype|--lc-messages|--lc-monetary|--lc-numeric|--lc-time)
				if [[ $token == *=* ]]; then
					value=${token#*=}
				else
					(( $# )) && [[ $1 != -* ]] || die "$option requires a value"
					value=$1
					shift
				fi
				value=$(unquote_argument "$value")
				case $option in
					-E|--encoding)
						case ${value^^} in
							UTF8|UTF-8) ;;
							*) die "unsupported encoding '$value'. Use UTF8" ;;
						esac
						;;
					-A|--auth) local_auth=$value; loopback_auth=$value ;;
					--auth-local) local_auth=$value ;;
					--auth-host) loopback_auth=$value ;;
					*)
						case $value in
							C|C.UTF-8|C.utf8|POSIX) ;;
							*) die "unsupported locale '$value'. Use C, C.UTF-8 or POSIX" ;;
						esac
						;;
				esac
				;;
			--no-locale) ;;
			*) printf 'Ignoring unsupported POSTGRES_INITDB_ARGS option %s\n' "$option" >&2 ;;
		esac
	done
	if [[ -n $POSTGRES_INITDB_WALDIR ]]; then
		printf 'Ignoring POSTGRES_INITDB_WALDIR. This image uses logical PGDATA persistence.\n' >&2
	fi
}

validate_auth() {
	local local_method=$1 loopback_method=$2 remote_method=$3
	case $local_method in
		trust|peer|password|md5|scram-sha-256) ;;
		*) die "unsupported local authentication method '$local_method'" ;;
	esac
	case $loopback_method in
		trust|password|md5|scram-sha-256) ;;
		*) die "unsupported host authentication method '$loopback_method'" ;;
	esac
	case $remote_method in
		trust|password|md5|scram-sha-256) ;;
		*) die "unsupported POSTGRES_HOST_AUTH_METHOD '$remote_method'" ;;
	esac
}

write_cluster_settings() {
	local hba_tmp
	hba_tmp=$(mktemp "$PGDATA/.stuntgres-image-hba.XXXXXX")
	printf '%s %s %s\n' "$local_auth" "$loopback_auth" "$remote_auth" > "$hba_tmp"
	mv -fT -- "$hba_tmp" "$hba_path"
	if [[ ! -e $PGDATA/postgresql.conf && ! -L $PGDATA/postgresql.conf ]]; then
		(
			set -o noclobber
			printf "listen_addresses = '*'\nunix_socket_directories = '/var/run/postgresql'\n" > "$PGDATA/postgresql.conf"
		)
	fi
}

stop_init() {
	local status=0
	if [[ -n $init_pid ]]; then
		kill -INT "$init_pid" 2>/dev/null || :
		wait "$init_pid" || status=$?
		init_pid=
	fi
	return "$status"
}

docker_process_sql() {
	psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --no-password \
		--no-psqlrc --dbname "$POSTGRES_DB" "$@"
}

process_init_files() {
	local file
	# Sourced init scripts can use the same psql command array as the official image.
	psql=(docker_process_sql)
	shopt -s nullglob
	for file in /docker-entrypoint-initdb.d/*; do
		case $file in
			*.sh)
				if [[ -x $file ]]; then
					printf '%s: running %s\n' "$0" "$file"
					"$file"
				else
					printf '%s: sourcing %s\n' "$0" "$file"
					. "$file"
				fi
				;;
			*.sql)     printf '%s: running %s\n' "$0" "$file"; docker_process_sql -f "$file" ;;
			*.sql.gz)  printf '%s: running %s\n' "$0" "$file"; gzip -dc "$file" | docker_process_sql ;;
			*.sql.xz)  printf '%s: running %s\n' "$0" "$file"; xzcat "$file" | docker_process_sql ;;
			*.sql.zst) printf '%s: running %s\n' "$0" "$file"; zstd -dc "$file" | docker_process_sql ;;
			*)         printf '%s: ignoring %s\n' "$0" "$file" ;;
		esac
	done
}

initialize_cluster() {
	local attempt ready=false
	local -x PGHOST=/var/run/postgresql PGHOSTADDR= PGPORT="${PGPORT:-5432}"
	local -x PGPASSWORD="${PGPASSWORD:-$POSTGRES_PASSWORD}" NOTIFY_SOCKET=
	init_pid=
	trap 'stop_init || :' EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM
	"$@" --bootstrap-database=postgres -h '' -p "$PGPORT" -k "$PGHOST" &
	init_pid=$!
	for (( attempt = 0; attempt < 120; attempt++ )); do
		if ! kill -0 "$init_pid" 2>/dev/null; then
			wait "$init_pid"
			die "initialization server exited before readiness"
		fi
		if pg_isready -q -U "$POSTGRES_USER" -d postgres; then
			ready=true
			break
		fi
		sleep 1
	done
	[[ $ready == true ]] || die "initialization server did not become ready"
	[[ -s $PGDATA/PG_VERSION ]] || die "initialization server did not publish PG_VERSION"

	local database_exists
	database_exists=$(docker_process_sql --dbname postgres --set db="$POSTGRES_DB" --tuples-only <<'SQL'
SELECT 1 FROM pg_database WHERE datname = :'db';
SQL
	)
	if [[ -z $database_exists ]]; then
		docker_process_sql --dbname postgres --set db="$POSTGRES_DB" <<'SQL'
CREATE DATABASE :"db";
SQL
	fi
	process_init_files
	stop_init
	trap - EXIT INT TERM
}

main() {
	if [[ ${1:-} == -* ]]; then
		set -- postgres "$@"
	fi
	if [[ ${1:-} != postgres ]]; then
		exec "$@"
	fi
	local arg
	for arg; do
		case $arg in
			--help|--version|-V) exec "$@" ;;
		esac
	done

	file_env POSTGRES_PASSWORD
	file_env POSTGRES_USER postgres
	file_env POSTGRES_DB "$POSTGRES_USER"
	file_env POSTGRES_INITDB_ARGS
	file_env POSTGRES_INITDB_WALDIR
	file_env POSTGRES_HOST_AUTH_METHOD scram-sha-256

	mkdir -p -- "$PGDATA"
	chmod 0700 -- "$PGDATA"
	if [[ $(id -u) == 0 ]]; then
		mkdir -p /var/run/postgresql
		chmod 03775 /var/run/postgresql
		find /var/run/postgresql -xdev ! -user postgres -exec chown --no-dereference postgres '{}' +
		find "$PGDATA" -xdev ! -user postgres -exec chown --no-dereference postgres '{}' +
		exec gosu postgres "$BASH_SOURCE" "$@"
	fi

	local hba_path="$PGDATA/.stuntgres-image-hba"
	local local_auth=trust loopback_auth=trust remote_auth=scram-sha-256 extra=
	local initialized=false
	if [[ -s $PGDATA/PG_VERSION ]]; then
		initialized=true
		if [[ -f $hba_path ]]; then
			read -r local_auth loopback_auth remote_auth extra < "$hba_path" ||
				die "cannot read cluster authentication settings"
			[[ -z $extra ]] || die "invalid cluster authentication settings"
		fi
	else
		check_bootstrap_password
		remote_auth=$POSTGRES_HOST_AUTH_METHOD
		parse_init_args
	fi
	validate_auth "$local_auth" "$loopback_auth" "$remote_auth"

	shift
	local -a command=(
		postgres
		--hba "local all all $local_auth"
		--hba "host all all 127.0.0.1/32 $loopback_auth"
		--hba "host all all ::1/128 $loopback_auth"
		--hba "host all all all $remote_auth"
		"$@"
	)
	if [[ $initialized == true ]]; then
		printf '\nPostgreSQL Database directory appears to contain a database; Skipping initialization\n\n'
	else
		write_cluster_settings
		initialize_cluster "${command[@]}"
		printf '\nPostgreSQL init process complete; ready for start up.\n\n'
	fi
	unset "${!POSTGRES_@}"
	exec "${command[@]}"
}

main "$@"
