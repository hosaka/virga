package ovn

// Addresses and ParseStatus are how the module reads the key and a database's status.
var (
	Addresses   = addresses
	ParseStatus = parseStatus
)

// NetworkReads is how many of a member's networks are read at once.
const NetworkReads = networkReads
