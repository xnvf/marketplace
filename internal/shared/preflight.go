package shared

type PreflightReport struct {
	Role      string           `json:"role"`
	Status    string           `json:"status"`
	Checks    []PreflightCheck `json:"checks"`
	CheckedAt int64            `json:"checked_at"`
}

type PreflightCheck struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	Required    bool   `json:"required"`
	Capability  string `json:"capability"`
	Message     string `json:"message"`
	Remediation string `json:"remediation,omitempty"`
	Path        string `json:"path,omitempty"`
}
