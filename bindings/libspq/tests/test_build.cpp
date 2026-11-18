#include <cstring>

#include "doctest.h"
#include "libspq-fe.h"
#include "libspq-ext.h"

TEST_CASE("build: versions") {
    CHECK(SPQlibVersion() == 180006);
    CHECK(SPQisthreadsafe() == 1);
    CHECK(std::strcmp(SPQXversion(), "0.1.0") == 0);
}
