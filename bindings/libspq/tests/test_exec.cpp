#include <array>
#include <cstring>
#include <string>
#include <thread>

#include "spqtest.h"

namespace {
void require_scalar(SPGresult *result, const char *expected) {
    REQUIRE(result != nullptr);
    REQUIRE(SPQresultStatus(result) == SPGRES_TUPLES_OK);
    REQUIRE(SPQntuples(result) == 1);
    REQUIRE(SPQnfields(result) == 1);
    REQUIRE(SPQgetisnull(result, 0, 0) == 0);
    const char *value = SPQgetvalue(result, 0, 0);
    REQUIRE(value != nullptr);
    CHECK(std::strcmp(value, expected) == 0);
}

void require_command(SPGresult *result, const char *expected) {
    REQUIRE(result != nullptr);
    REQUIRE(SPQresultStatus(result) == SPGRES_COMMAND_OK);
    const char *tag = SPQcmdStatus(result);
    REQUIRE(tag != nullptr);
    CHECK(std::strcmp(tag, expected) == 0);
}

void require_done(SPGconn *conn) {
    spqtest::Result extra(SPQgetResult(conn));
    REQUIRE(extra.r == nullptr);
}

struct Threads {
    std::array<std::thread, 4> workers;
    void join() {
        for (auto &worker : workers)
            if (worker.joinable()) worker.join();
    }
    ~Threads() { join(); }
};
}

TEST_CASE("exec: last result") {
    spqtest::Cluster cluster("exec-last-result");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    CHECK(SPQisnonblocking(conn) == 0);
    spqtest::Result last(SPQexec(conn, "SELECT 1; SELECT 2"));
    require_scalar(last, "2");
    const char *retained = SPQgetvalue(last, 0, 0);
    REQUIRE(retained != nullptr);
    require_done(conn);
    spqtest::Result next(SPQexec(conn, "SELECT 3"));
    require_scalar(next, "3");
    require_scalar(last, "2");
    CHECK(SPQgetvalue(last, 0, 0) == retained);
    CHECK(std::strcmp(retained, "2") == 0);
    require_done(conn);
    REQUIRE(SPQsetnonblocking(conn, 1) == 0);
    REQUIRE(SPQisnonblocking(conn) == 1);
    spqtest::Result nonblocking(SPQexec(conn, "SELECT 1; SELECT 2"));
    require_scalar(nonblocking, "2");
    CHECK(SPQisnonblocking(conn) == 1);
    require_done(conn);
    spqtest::Result resumed(SPQexec(conn, "SELECT 4"));
    require_scalar(resumed, "4");
    CHECK(SPQisnonblocking(conn) == 1);
    require_done(conn);
}

TEST_CASE("exec: error text accumulates") {
    spqtest::Cluster cluster("exec-error-accumulates");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    spqtest::Result result(SPQexec(conn, "SELECT pg_terminate_backend(pg_backend_pid())"));
    REQUIRE(result.r != nullptr);
    REQUIRE(SPQresultStatus(result) == SPGRES_FATAL_ERROR);
    const char *result_message = SPQresultErrorMessage(result);
    REQUIRE(result_message != nullptr);
    const std::string loss =
        "server closed the connection unexpectedly\n"
        "\tThis probably means the server terminated abnormally\n"
        "\tbefore or while processing the request.\n";
    CHECK(std::string(result_message) == loss);
    const char *connection_message = SPQerrorMessage(conn);
    REQUIRE(connection_message != nullptr);
    const std::string accumulated(connection_message);
    CHECK(accumulated ==
          "FATAL:  terminating connection due to administrator command\n" + loss);
    CHECK(SPQstatus(conn) == SPQ_CONNECTION_BAD);
    spqtest::Result dead(SPQexec(conn, "SELECT 1"));
    REQUIRE(dead.r == nullptr);
    connection_message = SPQerrorMessage(conn);
    REQUIRE(connection_message != nullptr);
    CHECK(std::string(connection_message) == "no connection to the server\n");
    CHECK(SPQresultStatus(result) == SPGRES_FATAL_ERROR);
    const char *retained_message = SPQresultErrorMessage(result);
    REQUIRE(retained_message != nullptr);
    CHECK(retained_message == result_message);
    CHECK(std::string(retained_message) == loss);
}

TEST_CASE("exec: discards pending") {
    spqtest::Cluster cluster("exec-discards-pending");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsendQuery(conn, "SELECT 7; SELECT 8") == 1);
    spqtest::Result own(SPQexec(conn, "SELECT 3"));
    require_scalar(own, "3");
    require_done(conn);
    spqtest::Result next(SPQexec(conn, "SELECT 4"));
    require_scalar(next, "4");
    require_done(conn);
}

TEST_CASE("exec: transaction status") {
    spqtest::Cluster cluster("exec-transaction-status");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    CHECK(SPQtransactionStatus(conn) == SPQTRANS_IDLE);
    spqtest::Result begin(SPQexec(conn, "BEGIN"));
    require_command(begin, "BEGIN");
    CHECK(SPQtransactionStatus(conn) == SPQTRANS_INTRANS);
    spqtest::Result failed(SPQexec(conn, "SELECT missing_exec_column"));
    REQUIRE(failed.r != nullptr);
    REQUIRE(SPQresultStatus(failed) == SPGRES_FATAL_ERROR);
    const char *message = SPQresultErrorMessage(failed);
    REQUIRE(message != nullptr);
    CHECK(std::string(message).find("column \"missing_exec_column\" does not exist") !=
          std::string::npos);
    CHECK(SPQtransactionStatus(conn) == SPQTRANS_INERROR);
    spqtest::Result rollback(SPQexec(conn, "ROLLBACK"));
    require_command(rollback, "ROLLBACK");
    CHECK(SPQtransactionStatus(conn) == SPQTRANS_IDLE);
    spqtest::Result recovered(SPQexec(conn, "SELECT 5"));
    require_scalar(recovered, "5");
    require_done(conn);
}

TEST_CASE("exec: two connections share data") {
    spqtest::Cluster cluster("exec-shared-data");
    spqtest::Conn writer(cluster);
    spqtest::Conn reader(cluster);
    REQUIRE(writer.c != nullptr);
    REQUIRE(reader.c != nullptr);
    REQUIRE(SPQstatus(writer) == SPQ_CONNECTION_OK);
    REQUIRE(SPQstatus(reader) == SPQ_CONNECTION_OK);
    spqtest::Result created(SPQexec(writer, "CREATE TABLE exec_shared_data (id integer)"));
    require_command(created, "CREATE TABLE");
    spqtest::Result inserted(SPQexec(writer,
        "INSERT INTO exec_shared_data (id) VALUES (4), (2), (4)"));
    require_command(inserted, "INSERT 0 3");
    const char *count = SPQcmdTuples(inserted);
    REQUIRE(count != nullptr);
    CHECK(std::strcmp(count, "3") == 0);
    spqtest::Result selected(SPQexec(reader, "SELECT id FROM exec_shared_data ORDER BY id"));
    REQUIRE(selected.r != nullptr);
    REQUIRE(SPQresultStatus(selected) == SPGRES_TUPLES_OK);
    REQUIRE(SPQntuples(selected) == 3);
    REQUIRE(SPQnfields(selected) == 1);
    const char *expected[] = {"2", "4", "4"};
    for (int row = 0; row < 3; ++row) {
        REQUIRE(SPQgetisnull(selected, row, 0) == 0);
        const char *value = SPQgetvalue(selected, row, 0);
        REQUIRE(value != nullptr);
        CHECK(std::strcmp(value, expected[row]) == 0);
    }
    require_done(writer);
    require_done(reader);
}

TEST_CASE("exec: threads") {
    spqtest::Cluster cluster("exec-threads");
    struct Outcome {
        int completed = 0;
        const char *failure = nullptr;
    };
    std::array<Outcome, 4> outcomes;
    Threads threads;
    for (size_t index = 0; index < threads.workers.size(); ++index) {
        threads.workers[index] = std::thread([&, index] {
            auto &outcome = outcomes[index];
            try {
                spqtest::Conn conn(cluster);
                if (!conn.c || SPQstatus(conn) != SPQ_CONNECTION_OK) {
                    outcome.failure = "connection failed";
                    return;
                }
                for (int statement = 0; statement < 500; ++statement) {
                    const std::string expected = std::to_string(index * 500 + statement);
                    const std::string sql = "SELECT " + expected;
                    spqtest::Result result(SPQexec(conn, sql.c_str()));
                    if (!result.r || SPQresultStatus(result) != SPGRES_TUPLES_OK ||
                        SPQntuples(result) != 1 || SPQnfields(result) != 1 ||
                        SPQgetisnull(result, 0, 0) != 0) {
                        outcome.failure = "expected a non-null single-row tuples result";
                        return;
                    }
                    const char *value = SPQgetvalue(result, 0, 0);
                    if (!value || expected != value) {
                        outcome.failure = "unexpected scalar value";
                        return;
                    }
                    ++outcome.completed;
                }
            } catch (...) {
                outcome.failure = "worker threw an exception";
            }
        });
    }
    threads.join();
    for (size_t index = 0; index < outcomes.size(); ++index) {
        INFO("worker " << index << ", completed " << outcomes[index].completed);
        INFO("failure: " << (outcomes[index].failure ? outcomes[index].failure : "none"));
        CHECK(outcomes[index].failure == nullptr);
        CHECK(outcomes[index].completed == 500);
    }
}

TEST_CASE("exec: connection loss") {
    spqtest::Cluster cluster("exec-connection-loss");
    spqtest::Conn victim(cluster);
    spqtest::Conn controller(cluster);
    REQUIRE(victim.c != nullptr);
    REQUIRE(controller.c != nullptr);
    REQUIRE(SPQstatus(victim) == SPQ_CONNECTION_OK);
    REQUIRE(SPQstatus(controller) == SPQ_CONNECTION_OK);
    const int pid = SPQbackendPID(victim);
    REQUIRE(pid > 0);
    const std::string sql = "SELECT pg_terminate_backend(" + std::to_string(pid) + ")";
    spqtest::Result terminated(SPQexec(controller, sql.c_str()));
    require_scalar(terminated, "t");
    require_done(controller);
    bool bad = false;
    for (int attempt = 0; attempt < 3; ++attempt) {
        spqtest::Result result(SPQexec(victim, "SELECT 1"));
        if (result.r) REQUIRE(SPQresultStatus(result) == SPGRES_FATAL_ERROR);
        const char *message = SPQerrorMessage(victim);
        REQUIRE(message != nullptr);
        const std::string copied_error(message);
        INFO("attempt " << attempt << ", error: " << copied_error);
        bad = SPQstatus(victim) == SPQ_CONNECTION_BAD;
        if (bad) break;
    }
    REQUIRE(bad);
    spqtest::Result dead(SPQexec(victim, "SELECT 1"));
    REQUIRE(dead.r == nullptr);
    const char *message = SPQerrorMessage(victim);
    REQUIRE(message != nullptr);
    const std::string copied_error(message);
    CHECK(copied_error.find("no connection to the server") != std::string::npos);
    CHECK(SPQstatus(victim) == SPQ_CONNECTION_BAD);
}

TEST_CASE("exec: null") {
    spqtest::Cluster cluster("exec-null");
    spqtest::Result no_connection(SPQexec(nullptr, "SELECT 1"));
    REQUIRE(no_connection.r == nullptr);
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    spqtest::Result no_query(SPQexec(conn, nullptr));
    REQUIRE(no_query.r == nullptr);
    const char *message = SPQerrorMessage(conn);
    REQUIRE(message != nullptr);
    const std::string copied_error(message);
    CHECK(copied_error == "command string is a null pointer\n");
    spqtest::Result empty(SPQexec(conn, ""));
    REQUIRE(empty.r != nullptr);
    CHECK(SPQresultStatus(empty) == SPGRES_EMPTY_QUERY);
    require_done(conn);
    spqtest::Result recovered(SPQexec(conn, "SELECT 6"));
    require_scalar(recovered, "6");
    require_done(conn);
}
