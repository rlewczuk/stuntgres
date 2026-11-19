#include "spq_int.h"
#include <string.h>

static int
field_ok(const SPGresult *res, int field)
{
	if (!res)
		return 0;
	if (field >= 0 && field < res->nfields)
		return 1;
	spq_internal_notice(&res->hooks, "column number %d is out of range 0..%d", field, res->nfields - 1);
	return 0;
}

static int
param_ok(const SPGresult *res, int param)
{
	if (!res)
		return 0;
	if (param >= 0 && param < res->nparams)
		return 1;
	spq_internal_notice(&res->hooks, "parameter number %d is out of range 0..%d", param, res->nparams - 1);
	return 0;
}

char *
SPQresStatus(SPQExecStatusType status)
{
	static const char *const names[] = {
		"PGRES_EMPTY_QUERY", "PGRES_COMMAND_OK", "PGRES_TUPLES_OK",
		"PGRES_COPY_OUT", "PGRES_COPY_IN", "PGRES_BAD_RESPONSE",
		"PGRES_NONFATAL_ERROR", "PGRES_FATAL_ERROR", "PGRES_COPY_BOTH",
		"PGRES_SINGLE_TUPLE", "PGRES_PIPELINE_SYNC", "PGRES_PIPELINE_ABORTED",
		"PGRES_TUPLES_CHUNK"
	};
	if ((unsigned int) status >= sizeof names / sizeof names[0])
		return "invalid ExecStatusType code";
	return (char *) names[status];
}

int
SPQbinaryTuples(const SPGresult *res)
{
	return res ? res->binary : 0;
}

char *
SPQfname(const SPGresult *res, int field)
{
	return field_ok(res, field) ? res->fields[field].name : NULL;
}

int
SPQfnumber(const SPGresult *res, const char *name)
{
	const char *key = name;
	char *folded = NULL;
	const unsigned char *p;
	int i;

	if (!res || !name || !*name || res->nfields == 0)
		return -1;
	for (p = (const unsigned char *) name; *p; ++p)
		if (*p == '"' || (*p >= 'A' && *p <= 'Z'))
			break;
	if (*p)
	{
		char *out;
		int quoted = 0;

		folded = malloc(strlen(name) + 1);
		if (!folded)
			return -1;
		out = folded;
		for (p = (const unsigned char *) name; *p; ++p)
		{
			if (*p == '"')
			{
				if (quoted && p[1] == '"')
				{
					*out++ = '"';
					++p;
				}
				else
					quoted = !quoted;
			}
			else
				*out++ = (!quoted && *p >= 'A' && *p <= 'Z') ? *p + ('a' - 'A') : *p;
		}
		*out = '\0';
		key = folded;
	}
	for (i = 0; i < res->nfields; ++i)
		if (strcmp(res->fields[i].name, key) == 0)
			break;
	free(folded);
	return i < res->nfields ? i : -1;
}

SPQOid
SPQftable(const SPGresult *res, int field)
{
	return field_ok(res, field) ? res->fields[field].tableid : SPQInvalidOid;
}

int
SPQftablecol(const SPGresult *res, int field)
{
	return field_ok(res, field) ? res->fields[field].columnid : 0;
}

int
SPQfformat(const SPGresult *res, int field)
{
	return field_ok(res, field) ? res->fields[field].format : 0;
}

SPQOid
SPQftype(const SPGresult *res, int field)
{
	return field_ok(res, field) ? res->fields[field].typid : SPQInvalidOid;
}

int
SPQfsize(const SPGresult *res, int field)
{
	return field_ok(res, field) ? res->fields[field].typlen : 0;
}

int
SPQfmod(const SPGresult *res, int field)
{
	return field_ok(res, field) ? res->fields[field].atttypmod : 0;
}

int
SPQnparams(const SPGresult *res)
{
	return res ? res->nparams : 0;
}

SPQOid
SPQparamtype(const SPGresult *res, int param)
{
	return param_ok(res, param) ? res->paramTypes[param] : SPQInvalidOid;
}

char *
SPQcmdTuples(SPGresult *res)
{
	if (!res)
		return "";
	if (!res->cmdTuplesOk)
	{
		spq_internal_notice(&res->hooks, "could not interpret result from server: %s", res->cmdStatus);
		return "";
	}
	return res->cmdTuples;
}

SPQOid
SPQoidValue(const SPGresult *res)
{
	return res ? res->oidValue : SPQInvalidOid;
}

size_t
SPQresultMemorySize(const SPGresult *res)
{
	return res ? res->memsize : 0;
}

void
SPQfreemem(void *ptr)
{
	free(ptr);
}
