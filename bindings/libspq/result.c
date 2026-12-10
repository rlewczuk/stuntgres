#include <stdlib.h>
#include <string.h>
#include "spq_int.h"

SPGresult *
spq_result_new(const struct spq_hooks *hooks, int status, int client_encoding)
{
	SPGresult *res = calloc(1, sizeof(*res));
	if (res == NULL)
		return NULL;
	res->status = status;
	res->client_encoding = client_encoding;
	if (hooks != NULL)
		res->hooks = *hooks;
	res->memsize = sizeof(*res);
	return res;
}

int
spq_result_set_fields(SPGresult *res, int nfields)
{
	if (nfields < 0 || res->fields != NULL)
		return 0;
	if (nfields == 0)
		return 1;
	res->fields = calloc((size_t) nfields, sizeof(*res->fields));
	if (res->fields == NULL)
		return 0;
	res->nfields = nfields;
	res->memsize += (size_t) nfields * sizeof(*res->fields);
	return 1;
}

int
spq_result_set_field(SPGresult *res, int i, char *name_owned, SPQOid tableid,
					 int columnid, int format, SPQOid typid, int typlen, int atttypmod)
{
	if (i < 0 || i >= res->nfields || name_owned == NULL)
	{
		free(name_owned);
		return 0;
	}
	struct spq_field *field = &res->fields[i];
	field->name = name_owned;
	field->tableid = tableid;
	field->columnid = columnid;
	field->format = format;
	field->typid = typid;
	field->typlen = typlen;
	field->atttypmod = atttypmod;
	res->memsize += strlen(name_owned) + 1;
	return 1;
}

int
spq_result_set_params(SPGresult *res, int nparams, const SPQOid *types)
{
	if (nparams < 0 || res->paramTypes != NULL || (nparams > 0 && types == NULL))
		return 0;
	if (nparams == 0)
		return 1;
	res->paramTypes = malloc((size_t) nparams * sizeof(*types));
	if (res->paramTypes == NULL)
		return 0;
	memcpy(res->paramTypes, types, (size_t) nparams * sizeof(*types));
	res->nparams = nparams;
	res->memsize += (size_t) nparams * sizeof(*types);
	return 1;
}

int
spq_result_set_command(SPGresult *res, const char *cmdStatus, size_t cmdStatusLen,
					   char *cmdTuples_owned, int cmdTuplesOk, SPQOid oidValue,
					   int binary, int suspended)
{
	size_t		n;

	if ((cmdStatusLen > 0 && cmdStatus == NULL) || cmdTuples_owned == NULL)
	{
		free(cmdTuples_owned);
		return 0;
	}
	n = cmdStatusLen < sizeof(res->cmdStatus) - 1 ? cmdStatusLen : sizeof(res->cmdStatus) - 1;
	if (n > 0)
		memcpy(res->cmdStatus, cmdStatus, n);
	res->cmdStatus[n] = '\0';
	res->cmdTuples = cmdTuples_owned;
	res->cmdTuplesOk = cmdTuplesOk;
	res->oidValue = oidValue;
	res->binary = binary;
	res->suspended = suspended;
	res->memsize += strlen(cmdTuples_owned) + 1;
	return 1;
}

int
spq_result_set_error(SPGresult *res, char *message_owned, char *query_owned)
{
	if (message_owned == NULL)
	{
		free(query_owned);
		return 0;
	}
	res->errMsg = message_owned;
	res->errQuery = query_owned;
	res->memsize += strlen(message_owned) + 1;
	if (query_owned != NULL)
		res->memsize += strlen(query_owned) + 1;
	return 1;
}

int
spq_result_set_error_fields(SPGresult *res, int nfields)
{
	if (nfields < 0 || res->errFields != NULL)
		return 0;
	if (nfields == 0)
		return 1;
	res->errFields = calloc((size_t) nfields, sizeof(*res->errFields));
	if (res->errFields == NULL)
		return 0;
	res->nerrFields = nfields;
	res->memsize += (size_t) nfields * sizeof(*res->errFields);
	return 1;
}

int
spq_result_set_error_field(SPGresult *res, int i, char code, char *value_owned)
{
	if (i < 0 || i >= res->nerrFields || value_owned == NULL)
	{
		free(value_owned);
		return 0;
	}
	res->errFields[i].code = code;
	res->errFields[i].value = value_owned;
	res->memsize += strlen(value_owned) + 1;
	return 1;
}

static unsigned int
spq_rd16(const unsigned char *p)
{
	return ((unsigned int) p[0] << 8) | p[1];
}

static int
spq_rd32(const unsigned char *p)
{
	return (int) (((uint32_t) p[0] << 24) | ((uint32_t) p[1] << 16) | ((uint32_t) p[2] << 8) | p[3]);
}

int
spq_result_load_rows(SPGresult *res, const char *data, size_t len, int ntups)
{
	size_t		ncells = (size_t) ntups * (size_t) res->nfields;
	unsigned char *p;
	unsigned char *end;
	char	   *pending = NULL;	/* where the terminator of the last value goes */
	size_t		cell = 0;

	if (ntups < 0 || res->cells != NULL || res->data != NULL)
		return 0;
	res->data = malloc(len + 1);
	res->cells = calloc(ncells > 0 ? ncells : 1, sizeof(struct spq_cell));
	if (res->data == NULL || res->cells == NULL)
		return 0;
	res->memsize += len + 1 + (ncells > 0 ? ncells : 1) * sizeof(struct spq_cell);
	if (len > 0)
		memcpy(res->data, data, len);
	p = (unsigned char *) res->data;
	end = p + len;
	for (int r = 0; r < ntups; r++)
	{
		unsigned int n;

		if (end - p < 2)
			return 0;
		n = spq_rd16(p);		/* read the header before it is overwritten */
		if (pending != NULL)
		{
			*pending = '\0';
			pending = NULL;
		}
		p += 2;
		if (n != (unsigned int) res->nfields)
			return 0;
		for (unsigned int f = 0; f < n; f++)
		{
			int			l;

			if (end - p < 4)
				return 0;
			l = spq_rd32(p);
			if (pending != NULL)
			{
				*pending = '\0';
				pending = NULL;
			}
			p += 4;
			if (l < 0)
			{
				res->cells[cell].len = -1;
				res->cells[cell].value = res->null_field;
			}
			else
			{
				if ((size_t) (end - p) < (size_t) l)
					return 0;
				res->cells[cell].len = l;
				res->cells[cell].value = (char *) p;
				p += l;
				pending = (char *) p;
			}
			cell++;
		}
	}
	if (pending != NULL)
		*pending = '\0';		/* the spare byte at data[len] */
	if (p != end)
		return 0;
	res->ntups = ntups;
	return 1;
}

void
SPQclear(SPGresult *res)
{
	if (res == NULL)
		return;
	for (int i = 0; i < res->nfields; i++)
		free(res->fields[i].name);
	free(res->fields);
	free(res->paramTypes);
	free(res->cells);
	free(res->data);
	free(res->cmdTuples);
	free(res->errMsg);
	free(res->errQuery);
	for (int i = 0; i < res->nerrFields; i++)
		free(res->errFields[i].value);
	free(res->errFields);
	free(res);
}

SPQExecStatusType
SPQresultStatus(const SPGresult *res)
{
	return res == NULL ? SPGRES_FATAL_ERROR : res->status;
}

int
SPQntuples(const SPGresult *res)
{
	return res == NULL ? 0 : res->ntups;
}

int
SPQnfields(const SPGresult *res)
{
	return res == NULL ? 0 : res->nfields;
}

static int
spq_tuple_field_valid(const SPGresult *res, int row, int column)
{
	if (res == NULL)
		return 0;
	if (row < 0 || row >= res->ntups)
	{
		spq_internal_notice(&res->hooks, "row number %d is out of range 0..%d", row, res->ntups - 1);
		return 0;
	}
	if (column < 0 || column >= res->nfields)
	{
		spq_internal_notice(&res->hooks, "column number %d is out of range 0..%d", column, res->nfields - 1);
		return 0;
	}
	return 1;
}

char *
SPQgetvalue(const SPGresult *res, int tup_num, int field_num)
{
	if (!spq_tuple_field_valid(res, tup_num, field_num))
		return NULL;
	return res->cells[(size_t) tup_num * res->nfields + field_num].value;
}

int
SPQgetlength(const SPGresult *res, int tup_num, int field_num)
{
	if (!spq_tuple_field_valid(res, tup_num, field_num))
		return 0;
	int len = res->cells[(size_t) tup_num * res->nfields + field_num].len;
	return len < 0 ? 0 : len;
}

int
SPQgetisnull(const SPGresult *res, int tup_num, int field_num)
{
	if (!spq_tuple_field_valid(res, tup_num, field_num))
		return 1;
	return res->cells[(size_t) tup_num * res->nfields + field_num].len < 0;
}

char *
SPQcmdStatus(SPGresult *res)
{
	return res == NULL ? NULL : res->cmdStatus;
}

char *
SPQresultErrorMessage(const SPGresult *res)
{
	return res == NULL || res->errMsg == NULL ? "" : res->errMsg;
}
