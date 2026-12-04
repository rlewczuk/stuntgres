package inquiry

import (
	"net/netip"

	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

func (rt SessionRuntime[H]) IdentityValue(ctx expr.Context, kind functions.IdentityKind, result *sqltype.Descriptor) (sqltype.Value, error) {
	h := rt.Host
	c, _ := ctx.(*exec.Context)
	identity, err := h.ExpressionIdentity(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	if kind != functions.IdentityCurrentSchema {
		return identity.Value(kind)
	}
	cache := h.CurrentSchemaResult()
	if h.InquiryCacheable() && cache.Type() != nil {
		return *cache, nil
	}
	h.LockEngine()
	defer h.UnlockEngine()
	read, path, err := h.CurrentSchemaPathLocked()
	if err != nil {
		return sqltype.Value{}, err
	}
	resultValue := sqltype.Null(result)
	if len(path) > 0 {
		resultValue = sqltype.String(result, read.Get(path[0]).Name())
	}
	if h.InquiryCacheable() {
		*cache = resultValue
	}
	return resultValue, nil
}

func (rt SessionRuntime[H]) PhysicalEndpoint(client bool) (netip.AddrPort, error) {
	return rt.Host.PhysicalEndpoint(client)
}

func (rt SessionRuntime[H]) CurrentSchemas(implicit bool, result *sqltype.Descriptor) (sqltype.Value, error) {
	h := rt.Host
	cache := h.SearchPathResults()
	results := *cache
	if results[0].Type() == nil || !h.InquiryCacheable() {
		h.LockEngine()
		defer h.UnlockEngine()
		read, paths, err := h.SearchPathsLocked()
		if err != nil {
			return sqltype.Value{}, err
		}
		names := make([]string, len(paths[1]))
		for i, path := range paths {
			for j, a := range path {
				names[j] = read.Get(a).Name()
			}
			results[i], err = sqltype.Names(result, names[:len(path)])
			if err != nil {
				return sqltype.Value{}, err
			}
		}
		if h.InquiryCacheable() {
			*cache = results
		}
	}
	if implicit {
		return results[1], nil
	}
	return results[0], nil
}

func (rt SessionRuntime[H]) MyTempNamespace() (uint32, error) {
	h := rt.Host
	h.LockEngine()
	defer h.UnlockEngine()
	namespace, err := h.TemporaryNamespaceLocked()
	if err != nil {
		return 0, err
	}
	return uint32(namespace.ObjectID), nil
}

func (rt SessionRuntime[H]) OtherTempNamespace(oid uint32) (bool, error) {
	h := rt.Host
	h.LockEngine()
	defer h.UnlockEngine()
	read, owner, err := h.NamespaceSessionLocked()
	if err != nil {
		return false, err
	}
	ns, _ := read.Namespace(ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.OID(oid)})
	return ns != nil && ns.Temporary != (ids.SessionToken{}) && ns.Temporary != owner.SessionToken, nil
}

func (rt SessionRuntime[H]) ListeningChannels(result *sqltype.Descriptor) ([]sqltype.Value, error) {
	h := rt.Host
	h.LockEngine()
	channels, err := h.ListeningChannelsLocked()
	h.UnlockEngine()
	if err != nil {
		return nil, err
	}
	if len(channels) == 0 {
		return nil, nil
	}
	values := make([]sqltype.Value, len(channels))
	i := 0
	for channel := range channels {
		values[i] = sqltype.String(result, channel)
		i++
	}
	return values, nil
}

func (rt SessionRuntime[H]) NotificationQueueUsage() (float64, error) {
	h := rt.Host
	h.LockEngine()
	defer h.UnlockEngine()
	return h.NotificationQueueUsageLocked()
}
