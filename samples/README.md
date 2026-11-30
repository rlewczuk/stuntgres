# Samples

Small projects that use stuntgres as the database of their integration tests and normal
PostgreSQL in production. They share one domain (a tiny shop), so they can be compared.

| Sample | Shows |
|---|---|
| [simple](simple/README.md) | Go, `database/sql`: the smallest setup |
| [gorm](gorm/README.md) | Go, GORM, goose migrations, separate migration and application users |
| [python](python/README.md) | Python, pytest, code written for psycopg 3 |
| [spring](spring/README.md) | Spring Boot, plain Spring JDBC, Flyway, separate users |
| [spring-jpa](spring-jpa/README.md) | The same with JPA and Hibernate |

Every README explains how the sample works and how to copy the setup into another project.

```sh
make sample-simple           # also sample-gorm, sample-python, sample-spring, sample-spring-jpa
make samples-check           # all of them
make samples-postgres-check  # run each production entry point against PostgreSQL in Docker
```

The targets build the wheel or jar they need, install the jar into `~/.m2`
(`MAVEN_REPO=<dir>` names another repository) and download third-party dependencies.
Dependencies stay inside each sample: the Go samples are separate modules, the Python
virtual environment is `.cswd/venv/samples-python`, and nothing is added to the root
project or the bindings.
