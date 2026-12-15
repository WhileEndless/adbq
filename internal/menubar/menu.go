// Package menubar renders native status menus from a platform-independent model.
package menubar

type Item struct {
	Title     string `json:"title"`
	Icon      string `json:"icon,omitempty"`
	Disabled  bool   `json:"disabled,omitempty"`
	Checked   bool   `json:"checked,omitempty"`
	Alternate bool   `json:"alternate,omitempty"` // shown in place of previous item when Option (⌥) is held
	Separator bool   `json:"separator,omitempty"`
	Children  []Item `json:"children,omitempty"`
	Run       func() `json:"-"`
}
