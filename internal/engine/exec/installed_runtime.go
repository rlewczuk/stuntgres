package exec

import "stuntgres/internal/engine/plan"

// installedRuntime is the evaluation context as installed extension nodes see
// it: the capability and family interfaces returned by plan.InstalledRuntime, with the Eval,
// Open and Advance methods and the helpers only they use. It holds only the
// context pointer, so returning it as any of the interfaces does not allocate.
type installedRuntime struct{ c *Context }

var _ plan.InstalledRuntime = installedRuntime{}

// Installed returns the context's runtime for installed extension nodes.
func (c *Context) Installed() plan.InstalledRuntime { return installedRuntime{c} }

func (r installedRuntime) ExtensionPaths() plan.ExtensionPathsRuntime { return r }

func (r installedRuntime) InsertUsername() plan.InsertUsernameRuntime { return r }

func (r installedRuntime) Amcheck() plan.AmcheckRuntime { return r }

func (r installedRuntime) Autoinc() plan.AutoincRuntime { return r }

func (r installedRuntime) Autoprewarm() plan.AutoprewarmRuntime { return r }

func (r installedRuntime) BtreeGiST() plan.BtreeGiSTRuntime { return r }

func (r installedRuntime) Pgcrypto() plan.PgcryptoRuntime { return r }

func (r installedRuntime) Cube() plan.CubeRuntime { return r }

func (r installedRuntime) Earth() plan.EarthRuntime { return r }

func (r installedRuntime) Seg() plan.SegRuntime { return r }

func (r installedRuntime) InstalledText() plan.InstalledTextRuntime { return r }

func (r installedRuntime) XML2() plan.XML2Runtime { return r }

func (r installedRuntime) StockFDW() plan.StockFDWRuntime { return r }

func (r installedRuntime) PgPrewarm() plan.PgPrewarmRuntime { return r }

func (r installedRuntime) PgStatStatementsReset() plan.PgStatStatementsResetRuntime { return r }

func (r installedRuntime) Pgstattuple() plan.PgstattupleRuntime { return r }

func (r installedRuntime) Pgsurgery() plan.PgsurgeryRuntime { return r }

func (r installedRuntime) Dblink() plan.InstalledDblinkRuntime { return r }

func (r installedRuntime) Pageinspect() plan.InstalledPageinspectRuntime { return r }

func (r installedRuntime) PgBuffercache() plan.InstalledPgBuffercacheRuntime { return r }

func (r installedRuntime) PgFreespace() plan.InstalledPgFreespaceRuntime { return r }

func (r installedRuntime) PgStatStatements() plan.InstalledPgStatStatementsRuntime { return r }

func (r installedRuntime) Pgvisibility() plan.InstalledPgvisibilityRuntime { return r }

func (r installedRuntime) PostgresFDW() plan.InstalledPostgresFDWRuntime { return r }
