package storagegovernor

const (
	// GiB is the binary unit used by both settings and filesystem projections.
	GiB int64 = 1 << 30

	minimumHostReserve = 2 * GiB
	maximumHostReserve = 20 * GiB
	maximumBaseBudget  = 20 * GiB
	// automaticBudgetMargin is how far short of the hard reserve an automatic allowance ends.
	automaticBudgetMargin = GiB
)

// Domain names the managed owner of bytes. Domains share the hard host reserve
// but retain their own usage and soft-budget policy.
type Domain string

const (
	DomainFiller      Domain = "filler"
	DomainDiagnostics Domain = "diagnostics"
)

// Policy is hot-applied to new reservations. AutomaticBudget selects
// AutomaticBudgetBytes when SoftBudgetBytes is zero. With both unset,
// the domain has no governor-owned soft limit and only the host reserve applies.
type Policy struct {
	SoftBudgetBytes int64
	AutomaticBudget bool
}

// HardReserveBytes preserves ten percent of a filesystem, bounded for small
// appliances and large NAS volumes.
func HardReserveBytes(totalBytes int64) int64 {
	if totalBytes <= 0 {
		return 0
	}
	reserve := totalBytes / 10
	if reserve < minimumHostReserve {
		return minimumHostReserve
	}
	if reserve > maximumHostReserve {
		return maximumHostReserve
	}
	return reserve
}

// AutomaticBudgetBytes is the allowance a domain gets when nobody set one: the
// bytes it needs (Governor.Need), or ten percent of the filesystem up to twenty GiB when it needs
// less, so there is room to start with. It ends short of attainableBytes, what the domain holds
// and what is free above the hard reserve together.
//
// Ending short keeps the allowance the limit met first, however full other files make the disk.
// Letting go of what is not needed makes room under a full allowance, and nothing does on a full
// disk.
func AutomaticBudgetBytes(totalBytes, attainableBytes, neededBytes int64) int64 {
	wanted := max(neededBytes, min(totalBytes/10, maximumBaseBudget))
	return max(min(wanted, attainableBytes-automaticBudgetMargin), 0)
}

func (p Policy) budget(totalBytes, attainableBytes, neededBytes int64) (int64, bool) {
	if p.SoftBudgetBytes > 0 {
		return p.SoftBudgetBytes, true
	}
	if p.AutomaticBudget {
		return AutomaticBudgetBytes(totalBytes, attainableBytes, neededBytes), true
	}
	return 0, false
}

func normalizeDomain(domain Domain) Domain {
	if domain == "" {
		return DomainFiller
	}
	return domain
}

func validDomain(domain Domain) bool {
	switch domain {
	case DomainFiller, DomainDiagnostics:
		return true
	default:
		return false
	}
}
