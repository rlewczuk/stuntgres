package fixture

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/testcontainers/testcontainers-go/exec"
)

var pgVector bool

// WithPgVector provisions the released pgvector 0.8.7 extension files in the
// existing pinned oracle only. Native engines acquire no extension capability.
func WithPgVector() StartupOption {
	return func() { pgVector = true }
}

func provisionPgVector(ctx context.Context) error {
	code, reader, err := Container.Exec(ctx, []string{"sh", "-eu", "-c", pgVectorInstall}, exec.Multiplexed())
	if err != nil {
		return fmt.Errorf("pgvector provisioning: %w", err)
	}
	output, readErr := io.ReadAll(reader)
	fmt.Fprintf(os.Stderr, "reference pgvector provisioning container=%s image=%s:\n%s\n", ContainerID, referenceImage, output)
	if readErr != nil {
		return fmt.Errorf("pgvector provisioning output: %w", readErr)
	}
	if code != 0 {
		return fmt.Errorf("pgvector provisioning exited %d", code)
	}
	return nil
}

// apt verifies signed metadata and the archive against its released SHA256. The
// exact package declares a PostgreSQL-18 floor beyond the pinned 18.6 minor, but
// its module keeps major-version ABI compatibility; install the files with the
// server package unchanged instead of upgrading the pinned oracle.
const pgVectorInstall = `
export LC_ALL=C DEBIAN_FRONTEND=noninteractive
version=0.8.7-2.pgdg12+1
provider=postgresql-18-pgvector
server=$(dpkg-query -W -f='${Version}' postgresql-18)
test "$server" = 18.6-1.pgdg12+2
test "$(dpkg --print-architecture)" = amd64
printf 'server-before=%s provider=%s version=%s\n' "$server" "$provider" "$version"
for source in /etc/apt/sources.list /etc/apt/sources.list.d/*; do
 test -f "$source" || continue
 while IFS= read -r line; do
  case "$line" in *trusted=yes*|*Trusted:\ yes*) echo "refusing unauthenticated source: $source" >&2; exit 1;; esac
 done < "$source"
done
apt-get -o APT::Update::Error-Mode=any -o Debug::Acquire::gpgv=true -o Acquire::AllowInsecureRepositories=false -o Acquire::AllowDowngradeToInsecureRepositories=false update
apt-cache policy "$provider" > /tmp/stuntgres-pgvector.policy
cat /tmp/stuntgres-pgvector.policy
grep -q "$version" /tmp/stuntgres-pgvector.policy
apt-cache show "$provider=$version" > /tmp/stuntgres-pgvector.metadata
test -s /tmp/stuntgres-pgvector.metadata
cat /tmp/stuntgres-pgvector.metadata
expected=
while IFS= read -r line; do
 case "$line" in SHA256:\ *) expected=${line#SHA256: };; esac
done < /tmp/stuntgres-pgvector.metadata
test -n "$expected"
mkdir -p /tmp/stuntgres-pgvector
cd /tmp/stuntgres-pgvector
apt-get download "$provider=$version"
archive=$(ls *.deb)
test -f "$archive"
dpkg-deb -f "$archive" Package Version Architecture Depends
sha256sum "$archive"
echo "$expected  $archive" | sha256sum -c -
test "$(dpkg-deb -f "$archive" Package)" = "$provider"
test "$(dpkg-deb -f "$archive" Version)" = "$version"
test "$(dpkg-deb -f "$archive" Architecture)" = amd64
case "$(dpkg-deb -f "$archive" Depends)" in
 "postgresql-18 (>> 18.7), libc6 (>= 2.14)") ;;
 *) echo "refusing unexpected pgvector dependencies" >&2; exit 1;;
esac
dpkg-deb -c "$archive"
if dpkg -i --force-depends "$archive" > /tmp/stuntgres-pgvector-install.log 2>&1; then
 cat /tmp/stuntgres-pgvector-install.log
else
 cat /tmp/stuntgres-pgvector-install.log >&2
 exit 1
fi
test "$(dpkg-query -W -f='${Version}' postgresql-18)" = "$server"
test "$(dpkg-query -W -f='${Version}' "$provider")" = "$version"
test -s /usr/lib/postgresql/18/lib/vector.so
test -f /usr/share/postgresql/18/extension/vector.control
grep -qx "default_version = '0.8.7'" /usr/share/postgresql/18/extension/vector.control
dpkg-query -W -f='${Package} ${Version} ${Architecture}\n' postgresql-18 postgresql-18-pgvector
`
