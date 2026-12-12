package core

import "stuntgres/internal/engine/ids"

const (
	procPgStatGetBgwriterBufWrittenClean            ids.OID = 2772
	procPgStatGetBgwriterMaxwrittenClean            ids.OID = 2773
	procPgStatGetBufAlloc                           ids.OID = 2859
	procPgStatGetBgwriterStatResetTime              ids.OID = 3075
	procPgStatGetCheckpointerNumTimed               ids.OID = 2769
	procPgStatGetCheckpointerNumRequested           ids.OID = 2770
	procPgStatGetCheckpointerNumPerformed           ids.OID = 6377
	procPgStatGetCheckpointerRestartpointsTimed     ids.OID = 6327
	procPgStatGetCheckpointerRestartpointsRequested ids.OID = 6328
	procPgStatGetCheckpointerRestartpointsPerformed ids.OID = 6329
	procPgStatGetCheckpointerWriteTime              ids.OID = 3160
	procPgStatGetCheckpointerSyncTime               ids.OID = 3161
	procPgStatGetCheckpointerBuffersWritten         ids.OID = 2771
	procPgStatGetCheckpointerSlruWritten            ids.OID = 6366
	procPgStatGetCheckpointerStatResetTime          ids.OID = 6314
	procPgStatGetXactFunctionCalls                  ids.OID = 3046
	procPgStatGetXactFunctionTotalTime              ids.OID = 3047
	procPgStatGetXactFunctionSelfTime               ids.OID = 3048
	procPgStatGetFunctionCalls                      ids.OID = 2978
	procPgStatGetFunctionTotalTime                  ids.OID = 2979
	procPgStatGetFunctionSelfTime                   ids.OID = 2980
	procPgStatGetArchiver                           ids.OID = 3195
	procPgStatGetSlru                               ids.OID = 2306
	procPgStatGetWal                                ids.OID = 1136
	procPgShowReplicationOriginStatus               ids.OID = 6014
	procPgGetReplicationSlots                       ids.OID = 3781
	procPgStatGetSubscription                       ids.OID = 6118
	procPgStatGetSubscriptionStats                  ids.OID = 6231
	procPgGetShmemAllocations                       ids.OID = 5052
	procPgGetShmemAllocationsNuma                   ids.OID = 4100
	procPgGetAios                                   ids.OID = 6399
	procPgGetBackendMemoryContexts                  ids.OID = 2282
	procPgConfig                                    ids.OID = 3400
	procPgShowAllFileSettings                       ids.OID = 3329
	procPgIdentFileMappings                         ids.OID = 6250
	procPgHbaFileRules                              ids.OID = 3401
	procPgStatGetDbConflictTablespace               ids.OID = 3065
	procPgStatGetDbConflictLock                     ids.OID = 3066
	procPgStatGetDbConflictSnapshot                 ids.OID = 3067
	procPgStatGetDbConflictBufferpin                ids.OID = 3068
	procPgStatGetDbConflictStartupDeadlock          ids.OID = 3069
	procPgStatGetDbConflictLogicalslot              ids.OID = 6309
)
