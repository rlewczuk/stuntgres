#include <cerrno>
#include <csignal>
#include <cstring>
#include <sys/wait.h>
#include <unistd.h>

#include "spqtest.h"

namespace {
volatile sig_atomic_t child_stage = 10;
void child_timeout(int) { _exit(child_stage); }
}

TEST_CASE("fork: child is refused") {
    spqtest::Cluster cluster("fork-child-refused");
    spqtest::Conn parent(cluster);
    REQUIRE(parent.c != nullptr);
    REQUIRE(SPQstatus(parent) == SPQ_CONNECTION_OK);
    const int socket = SPQsocket(parent);
    REQUIRE(socket >= 0);
    const std::string conninfo = cluster.conninfo();
    const char *child_message =
        "libspq cannot be used in a process forked after the library was loaded\n";
    const pid_t pid = fork();
    if (pid == 0) {
        alarm(10);
        if (signal(SIGALRM, child_timeout) == SIG_ERR) _exit(11);
        SPGconn *fresh = SPQconnectdb(conninfo.c_str());
        if (fresh == nullptr) _exit(1);
        if (SPQstatus(fresh) != SPQ_CONNECTION_BAD) _exit(2);
        const char *error = SPQerrorMessage(fresh);
        if (error == nullptr || std::strcmp(error, child_message) != 0) _exit(3);
        if (SPQsocket(fresh) != -1) _exit(4);
        if (SPQstatus(parent) != SPQ_CONNECTION_BAD) _exit(5);
        error = SPQerrorMessage(parent);
        if (error == nullptr || std::strcmp(error, child_message) != 0) _exit(6);
        if (SPQsocket(parent) != -1) _exit(7);
        child_stage = 8;
        SPQfinish(fresh);
        child_stage = 9;
        SPQfinish(parent);
        _exit(0);
    }
    REQUIRE(pid >= 0);
    int status = 0;
    pid_t waited;
    do {
        waited = waitpid(pid, &status, 0);
    } while (waited == -1 && errno == EINTR);
    REQUIRE(waited == pid);
    REQUIRE(WIFEXITED(status));
    CHECK(WEXITSTATUS(status) == 0);
    CHECK(SPQstatus(parent) == SPQ_CONNECTION_OK);
    CHECK(std::strcmp(SPQerrorMessage(parent), "") == 0);
    CHECK(SPQsocket(parent) == socket);
    CHECK(SPQsocket(parent) >= 0);
}
