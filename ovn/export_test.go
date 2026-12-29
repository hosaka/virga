package ovn

// Addresses and ParseStatus are how the module reads the key and a database's status.
var (
	Addresses   = addresses
	ParseStatus = parseStatus
)

// CentralGates adds the gates on the centrals to a plan, with whether that stops the apps.
var CentralGates = centralGates

// Commands are the programs that an observation runs in a central.
func Commands() []string {
	return []string{northboundStatus[0], southboundStatus[0], listTable[0]}
}

// NetworkReads is how many of a member's networks are read at once.
const NetworkReads = networkReads
