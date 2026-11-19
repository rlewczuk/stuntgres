#include "spqtest.h"
#include <cerrno>
#include <cstdlib>
#include <cstring>
#include <map>
#include <thread>
#include <sys/wait.h>
#include <unistd.h>

namespace {
struct Meta { const char *key, *env, *compiled, *label, *display; int size; };
// Literal CLIENT 3.4 oracle, independent of the implementation.
const Meta golden[] = {
    {"service","PGSERVICE",nullptr,"Database-Service","",20},
    {"user","PGUSER",nullptr,"Database-User","",20},
    {"password","PGPASSWORD",nullptr,"Database-Password","*",20},
    {"passfile","PGPASSFILE",nullptr,"Database-Password-File","",64},
    {"channel_binding","PGCHANNELBINDING","disable","Channel-Binding","",8},
    {"connect_timeout","PGCONNECT_TIMEOUT",nullptr,"Connect-timeout","",10},
    {"dbname","PGDATABASE",nullptr,"Database-Name","",20},
    {"host","PGHOST",nullptr,"Database-Host","",40},
    {"hostaddr","PGHOSTADDR",nullptr,"Database-Host-IP-Address","",45},
    {"port","PGPORT","5432","Database-Port","",6},
    {"client_encoding","PGCLIENTENCODING",nullptr,"Client-Encoding","",10},
    {"options","PGOPTIONS","","Backend-Options","",40},
    {"application_name","PGAPPNAME",nullptr,"Application-Name","",64},
    {"fallback_application_name",nullptr,nullptr,"Fallback-Application-Name","",64},
    {"keepalives",nullptr,nullptr,"TCP-Keepalives","",1},
    {"keepalives_idle",nullptr,nullptr,"TCP-Keepalives-Idle","",10},
    {"keepalives_interval",nullptr,nullptr,"TCP-Keepalives-Interval","",10},
    {"keepalives_count",nullptr,nullptr,"TCP-Keepalives-Count","",10},
    {"tcp_user_timeout",nullptr,nullptr,"TCP-User-Timeout","",10},
    {"sslmode","PGSSLMODE","disable","SSL-Mode","",12},
    {"sslnegotiation","PGSSLNEGOTIATION","postgres","SSL-Negotiation","",9},
    {"sslcompression","PGSSLCOMPRESSION","0","SSL-Compression","",1},
    {"sslcert","PGSSLCERT",nullptr,"SSL-Client-Cert","",64},
    {"sslkey","PGSSLKEY",nullptr,"SSL-Client-Key","",64},
    {"sslcertmode","PGSSLCERTMODE",nullptr,"SSL-Client-Cert-Mode","",8},
    {"sslpassword",nullptr,nullptr,"SSL-Client-Key-Password","*",20},
    {"sslrootcert","PGSSLROOTCERT",nullptr,"SSL-Root-Certificate","",64},
    {"sslcrl","PGSSLCRL",nullptr,"SSL-Revocation-List","",64},
    {"sslcrldir","PGSSLCRLDIR",nullptr,"SSL-Revocation-List-Dir","",64},
    {"sslsni","PGSSLSNI","1","SSL-SNI","",1},
    {"requirepeer","PGREQUIREPEER",nullptr,"Require-Peer","",10},
    {"require_auth","PGREQUIREAUTH",nullptr,"Require-Auth","",14},
    {"min_protocol_version","PGMINPROTOCOLVERSION",nullptr,"Min-Protocol-Version","",6},
    {"max_protocol_version","PGMAXPROTOCOLVERSION",nullptr,"Max-Protocol-Version","",6},
    {"ssl_min_protocol_version","PGSSLMINPROTOCOLVERSION","TLSv1.2","SSL-Minimum-Protocol-Version","",8},
    {"ssl_max_protocol_version","PGSSLMAXPROTOCOLVERSION",nullptr,"SSL-Maximum-Protocol-Version","",8},
    {"gssencmode","PGGSSENCMODE","disable","GSSENC-Mode","",8},
    {"krbsrvname","PGKRBSRVNAME","postgres","Kerberos-service-name","",20},
    {"gsslib","PGGSSLIB",nullptr,"GSS-library","",7},
    {"gssdelegation","PGGSSDELEGATION","0","GSS-delegation","",1},
    {"replication",nullptr,nullptr,"Replication","D",5},
    {"target_session_attrs","PGTARGETSESSIONATTRS","any","Target-Session-Attrs","",15},
    {"load_balance_hosts","PGLOADBALANCEHOSTS","disable","Load-Balance-Hosts","",8},
    {"scram_client_key",nullptr,nullptr,"SCRAM-Client-Key","D",64},
    {"scram_server_key",nullptr,nullptr,"SCRAM-Server-Key","D",64},
    {"oauth_issuer",nullptr,nullptr,"OAuth-Issuer","",40},
    {"oauth_client_id",nullptr,nullptr,"OAuth-Client-ID","",40},
    {"oauth_client_secret",nullptr,nullptr,"OAuth-Client-Secret","*",40},
    {"oauth_scope",nullptr,nullptr,"OAuth-Scope","",15},
    {"sslkeylogfile",nullptr,nullptr,"SSL-Key-Log-File","D",64}
};
using Values = std::map<std::string, std::string>;
bool equal(const char *a, const char *b) { return a && b ? std::strcmp(a,b) == 0 : a == b; }
SPQconninfoOption &option(SPQconninfoOption *p, const char *key) {
    for (int i = 0; i < 50; ++i) if (equal(p[i].keyword,key)) return p[i];
    FAIL("missing option");
    return p[0];
}
void check(SPQconninfoOption *p, const Values &values = {}) {
    REQUIRE(p != nullptr);
    for (int i = 0; i < 50; ++i) {
        const auto &g = golden[i]; const auto &r = p[i];
        INFO(g.key);
        CHECK(equal(r.keyword,g.key)); CHECK(equal(r.envvar,g.env));
        CHECK(equal(r.compiled,g.compiled)); CHECK(equal(r.label,g.label));
        CHECK(equal(r.dispchar,g.display)); CHECK(r.dispsize == g.size);
        auto v = values.find(g.key);
        CHECK(equal(r.val,v == values.end() ? nullptr : v->second.c_str()));
    }
    CHECK(p[50].keyword == nullptr); CHECK(p[50].envvar == nullptr);
    CHECK(p[50].compiled == nullptr); CHECK(p[50].val == nullptr);
    CHECK(p[50].label == nullptr); CHECK(p[50].dispchar == nullptr); CHECK(p[50].dispsize == 0);
}
Values defaults() {
    return {{"user","postgres"},{"dbname","postgres"},{"channel_binding","disable"},
        {"port","5432"},{"options",""},{"sslmode","disable"},{"sslnegotiation","postgres"},
        {"sslcompression","0"},{"sslsni","1"},{"ssl_min_protocol_version","TLSv1.2"},
        {"gssencmode","disable"},{"krbsrvname","postgres"},{"gssdelegation","0"},
        {"target_session_attrs","any"},{"load_balance_hosts","disable"}};
}
struct Options {
    SPQconninfoOption *p;
    explicit Options(SPQconninfoOption *v) : p(v) {}
    ~Options() { SPQconninfoFree(p); }
    Options(const Options &) = delete;
};
struct Env {
    const char *key; bool present; std::string old;
    explicit Env(const char *k) : key(k), present(std::getenv(k) != nullptr), old(present ? std::getenv(k) : "") { setenv(key,"hostile",1); }
    ~Env() { if (present) setenv(key,old.c_str(),1); else unsetenv(key); }
};
}

TEST_CASE("conninfo: parse") {
    spqtest::Cluster cluster("conninfo-parse");
    for (const char *s : {static_cast<const char *>(nullptr), "", " \t\r\n"}) {
        char sentinel = 0; char *err = &sentinel;
        Options o(SPQconninfoParse(s,&err)); check(o.p); CHECK(err == nullptr);
    }
    struct Case { const char *input; Values values; };
    for (const auto &c : {
        Case{"host=''",{{"host",""}}},
        Case{"host='' port=5433 host=last",{{"host","last"},{"port","5433"}}},
        Case{"password='a\\'b\\\\c'",{{"password","a'b\\c"}}},
        Case{"postgresql://u%20x:p%40x@h:5433/db?host=other&host=last",{{"user","u x"},{"password","p@x"},{"dbname","db"},{"host","last"},{"port","5433"}}}}) {
        Options o(SPQconninfoParse(c.input,nullptr)); check(o.p,c.values);
    }
}

TEST_CASE("conninfo: parse error") {
    spqtest::Cluster cluster("conninfo-error");
    const std::pair<const char *,const char *> cases[] = {
        {"host","missing \"=\" after \"host\" in connection info string\n"},
        {"host='x","unterminated quoted string in connection info string\n"},
        {"bogus=x","invalid connection option \"bogus\"\n"},
        {"postgresql://h%00","forbidden value %00 in percent-encoded value: \"h%00\"\n"},
        {"postgresql://h?bogus=%xy","invalid percent-encoded token: \"%xy\"\n"}
    };
    for (const auto &c : cases) {
        char *err = nullptr;
        CHECK(SPQconninfoParse(c.first,&err) == nullptr); REQUIRE(err != nullptr);
        CHECK(equal(err,c.second));
        Options good(SPQconninfoParse("",nullptr)); check(good.p);
        CHECK(equal(err,c.second)); SPQfreemem(err);
        CHECK(SPQconninfoParse(c.first,nullptr) == nullptr);
    }
}

TEST_CASE("conninfo: defaults") {
    spqtest::Cluster cluster("conninfo-defaults");
    Env a("PGUSER"), b("PGDATABASE"), c("PGPORT"), d("PGSERVICE"), e("PGPASSFILE");
    Options o(SPQconndefaults()); check(o.p,defaults());
}

TEST_CASE("conninfo: of a connection") {
    spqtest::Cluster cluster("conninfo-connection");
    CHECK(SPQconninfo(nullptr) == nullptr);
    const std::string longname = std::string(62,'a') + "éz";
    struct Case { std::string input, user, db; };
    for (const auto &c : {Case{"","postgres","postgres"}, Case{"user='' dbname=''","postgres","postgres"},
        Case{"user=alice dbname=app password=secret connect_timeout=7 sslmode=require","alice","app"},
        Case{"user="+longname,std::string(62,'a'),std::string(62,'a')},
        Case{"user=alice dbname="+longname,"alice",std::string(62,'a')}}) {
        spqtest::Conn conn(cluster,c.input.c_str()); REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
        std::string before = SPQerrorMessage(conn);
        Options o(SPQconninfo(conn)); auto want = defaults();
        want["host"] = cluster.host; want["user"] = c.user; want["dbname"] = c.db;
        if (c.user == "alice" && c.db == "app") { want["password"]="secret"; want["connect_timeout"]="7"; want["sslmode"]="require"; }
        check(o.p,want); CHECK(std::string(SPQerrorMessage(conn)) == before);
    }
    const std::string multiInput = "user=alice dbname=app port=5432,5433 host=" + cluster.host + ",ignored";
    spqtest::Conn multi(cluster,multiInput.c_str());
    REQUIRE(SPQstatus(multi) == SPQ_CONNECTION_OK);
    Options o(SPQconninfo(multi)); REQUIRE(o.p != nullptr); CHECK(equal(option(o.p,"port").val,"5432"));
    CHECK(equal(option(o.p,"host").val,cluster.host.c_str()));
}

TEST_CASE("conninfo: ownership and threads") {
    spqtest::Cluster cluster("conninfo-ownership");
    for (int order = 0; order < 2; ++order) {
        SPGconn *conn = SPQconnectdb(cluster.conninfo().c_str()); REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
        auto *a = SPQconndefaults(); auto *b = SPQconndefaults();
        Options parsed(SPQconninfoParse("host=kept",nullptr));
        REQUIRE(a != nullptr); REQUIRE(b != nullptr);
        auto &port = option(a,"port"); REQUIRE(port.compiled != nullptr); REQUIRE(port.val != nullptr);
        CHECK(port.compiled != port.val); port.compiled[0] = '6'; CHECK(equal(port.val,"5432"));
        a[0].keyword[0]='S'; a[0].envvar[0]='X'; a[0].label[0]='X';
        check(b,defaults()); check(parsed.p,{{"host","kept"}});
        if (order == 0) { SPQconninfoFree(a); check(b,defaults()); SPQconninfoFree(b); }
        else { SPQconninfoFree(b); CHECK(equal(port.val,"5432")); SPQconninfoFree(a); }
        SPQconninfoOption *snapshot = nullptr; bool ok = false;
        std::thread first([&] { snapshot=SPQconninfo(conn); ok=snapshot && equal(snapshot[1].val,"alice"); });
        first.join(); REQUIRE(ok); CHECK(SPQstatus(conn) == SPQ_CONNECTION_OK); SPQfinish(conn);
        bool survived = false;
        std::thread second([&] { survived=equal(snapshot[6].val,"app"); SPQconninfoFree(snapshot); });
        second.join(); CHECK(survived);
    }
}

TEST_CASE("conninfo: free null") {
    spqtest::Cluster cluster("conninfo-free-null"); SPQconninfoFree(nullptr);
}

TEST_CASE("conninfo: fork") {
    spqtest::Cluster cluster("conninfo-fork"); spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    Options a(SPQconndefaults()), b(SPQconninfoParse("host=kept",nullptr)), c(SPQconninfo(conn));
    REQUIRE(a.p != nullptr); REQUIRE(b.p != nullptr); REQUIRE(c.p != nullptr);
    pid_t pid = fork(); REQUIRE(pid >= 0);
    if (pid == 0) {
        alarm(10); char sentinel = 0; char *err = &sentinel;
        if (SPQconninfoParse("",&err) != nullptr || err != nullptr) _exit(1);
        if (SPQconndefaults() != nullptr || SPQconninfo(conn) != nullptr) _exit(2);
        SPQconninfoFree(nullptr); SPQconninfoFree(a.p); SPQconninfoFree(b.p); SPQconninfoFree(c.p); _exit(0);
    }
    int status = 0; pid_t waited;
    do { waited=waitpid(pid,&status,0); } while (waited < 0 && errno == EINTR);
    REQUIRE(waited == pid); REQUIRE(WIFEXITED(status)); CHECK(WEXITSTATUS(status) == 0);
    check(a.p,defaults()); check(b.p,{{"host","kept"}});
    CHECK(equal(option(c.p,"user").val,"alice")); CHECK(SPQstatus(conn) == SPQ_CONNECTION_OK);
}
