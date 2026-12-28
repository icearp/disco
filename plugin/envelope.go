package plugin

// The lines of the JSON Lines transport. Their keys begin with a lower-case letter, as
// in the wire example of docs/architecture.md, where a record's own fields are column
// IDs.

// The ops a request can name.
const (
	opDescribe    = "describe"
	opOpen        = "open"
	opPartitions  = "partitions"
	opSubAccounts = "subAccounts"
	opRegions     = "regions"
	opCollect     = "collect"
	opClose       = "close"

	opCheckPermissions = "checkPermissions"

	// opCancel stops the request that has the same id. It gets no answer of its own:
	// the request it stops ends as it would have, usually with the code Canceled.
	opCancel = "cancel"
)

// The keys under which a record travels.
const (
	keyResource = "resource"
	keyQuota    = "quota"
)

// request is one line from the core to the plugin.
type request struct {
	Id         int32             `json:"id"`
	Op         string            `json:"op"`
	Options    map[string]string `json:"options,omitempty"`
	Partition  Partition         `json:"partition,omitzero"`
	SubAccount SubAccount        `json:"subAccount,omitzero"`
	Unit       Unit              `json:"unit,omitzero"`
}

// answer is one line from the plugin to the core. A request with one answer gets one
// line that carries the answer, or an end line with an error code. A stream gets a line
// for each record and then an end line.
type answer struct {
	Id          int32        `json:"id"`
	Descriptor  *Descriptor  `json:"descriptor,omitempty"`
	Identity    *Identity    `json:"identity,omitempty"`
	Partitions  []Partition  `json:"partitions,omitzero"`
	SubAccounts []SubAccount `json:"subAccounts,omitzero"`
	Regions     []Region     `json:"regions,omitzero"`
	Resource    *Resource    `json:"resource,omitempty"`
	Quota       *Quota       `json:"quota,omitempty"`

	PermissionCheck *PermissionCheck `json:"permissionCheck,omitempty"`

	// End marks the last line of a request. Complete is the complete claim, Error the
	// code of the error that ended the request, and Records the number of record lines
	// the plugin sent for it, which every end line of a stream carries.
	End      bool   `json:"end,omitempty"`
	Complete bool   `json:"complete,omitempty"`
	Error    string `json:"error,omitempty"`
	Records  *int32 `json:"records,omitempty"`
}
