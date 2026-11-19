#include "spq_int.h"
#include "_cgo_export.h"

#include <stdlib.h>

SPQconninfoOption *
spq_conninfo_new(int n)
{
	return calloc((size_t) n + 1, sizeof(SPQconninfoOption));
}

void
spq_conninfo_set(SPQconninfoOption *options, int i, char *keyword_owned,
				 char *envvar_owned, char *compiled_owned, char *val_owned,
				 char *label_owned, char *dispchar_owned, int dispsize)
{
	SPQconninfoOption *o = &options[i];

	o->keyword = keyword_owned;
	o->envvar = envvar_owned;
	o->compiled = compiled_owned;
	o->val = val_owned;
	o->label = label_owned;
	o->dispchar = dispchar_owned;
	o->dispsize = dispsize;
}

SPQconninfoOption *
SPQconninfoParse(const char *conninfo, char **errmsg)
{
	if (errmsg != NULL)
		*errmsg = NULL;
	if (spq_in_child())
		return NULL;
	return spqgo_conninfo_parse((char *) (conninfo != NULL ? conninfo : ""), errmsg);
}

SPQconninfoOption *
SPQconndefaults(void)
{
	if (spq_in_child())
		return NULL;
	return spqgo_conndefaults();
}

SPQconninfoOption *
SPQconninfo(SPGconn *conn)
{
	if (!spq_conn_usable(conn))
		return NULL;
	return spqgo_conninfo(conn->handle);
}

void
SPQconninfoFree(SPQconninfoOption *options)
{
	if (options == NULL)
		return;
	for (SPQconninfoOption *o = options; o->keyword != NULL; o++)
	{
		free(o->keyword);
		free(o->envvar);
		free(o->compiled);
		free(o->val);
		free(o->label);
		free(o->dispchar);
	}
	free(options);
}
