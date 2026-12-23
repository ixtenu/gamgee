package proto

// Layout is the terminal's window layout, serialized as JSON in Tlayout (in
// answer to Hgetlayout).  Windows are listed back to front.
type Layout struct {
	Screen   [2]int         `json:"screen"`
	DpScreen [2]float64     `json:"dp,omitempty"`
	Windows  []WindowLayout `json:"windows"`
}

// WindowLayout describes one open window in Tlayout or Hsetlayout.
type WindowLayout struct {
	Tag     int    `json:"tag"`
	Rect    [4]int `json:"rect"` // [minX, minY, maxX, maxY]
	Origin  int    `json:"origin,omitempty"`
	P0      int    `json:"p0,omitempty"`
	P1      int    `json:"p1,omitempty"`
	SelBack bool   `json:"selback,omitempty"`
	Color   int    `json:"color,omitempty"`
	Current bool   `json:"current,omitempty"`
	Work    bool   `json:"work,omitempty"`
	Jump    bool   `json:"jump,omitempty"`
	Front   bool   `json:"front,omitempty"`
}

// SetLayout is sent by the host as JSON in Hsetlayout to restore windows and
// bind their files to the terminal in one step.  Windows are listed back to
// front.
type SetLayout struct {
	Screen  [2]int          `json:"screen"`
	Files   []SetLayoutFile `json:"files,omitempty"`
	Windows []WindowLayout  `json:"windows"`
}

// SetLayoutFile describes one non-command file whose windows appear in
// SetLayout.Windows.  Runes is the file's total length in runes, matching the
// host's initialized rasp.
type SetLayoutFile struct {
	Tag        int    `json:"tag"`
	Runes      int    `json:"runes"`
	Tab        int    `json:"tab,omitempty"`
	Expand     bool   `json:"expand,omitempty"`
	Indent     bool   `json:"indent,omitempty"`
	Shell      bool   `json:"shell,omitempty"`
	ShellAlive bool   `json:"shell_alive,omitempty"`
	ShellPWD   string `json:"shell_pwd,omitempty"`
}
