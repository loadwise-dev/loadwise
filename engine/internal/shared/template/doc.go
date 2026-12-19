// Package template holds the markup element model of the accessibility rules and the tolerant template parser that
// fills it (lib/accessibility/template-*.ts and companions), plus the three small lib/shared/system files this unit
// owns. Offsets are UTF-8 byte offsets, as everywhere in the engine; the lines and columns of the model are one-based
// and count UTF-16 units, as the TypeScript reports them.
package template
