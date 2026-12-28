package coreautofocus_test

import "testing"

func TestLayerWhoseStateTheOwnerKeeps(t *testing.T) {
	variants(t, `const Toolbar = ({ picked, menuOpen, onMenuOpenChange }) => <div>
  <button disabled={!picked || !editable} aria-label="Move" onClick={() => picked && onMenuOpenChange(!menuOpen)}><Icon /></button>
  {menuOpen && picked && (
    <>
      <div className="fixed inset-0 z-10" onClick={() => onMenuOpenChange(false)} />
      <div className="menu"><Item /></div>
    </>
  )}
</div>;`, map[string]string{
		"onMenuOpenChange(!menuOpen)":    "onMenuOpenChange(true)",
		"onMenuOpenChange(!menuOpen)}":   "onListOpenChange(!menuOpen)}",
		"disabled={!picked ||":           "disabled={menuOpen ||",
		"{menuOpen && picked && (":       "{listOpen && picked && (",
		`className="fixed inset-0 z-10"`: `className="mark"`,
	}, jsxPage)
}

const styledLayer = `const Preview = React.createClass({
  componentDidMount: function() {
    document.addEventListener("keydown", this.handleKeyDown, false);
  },
  KEY_ESC: 27,
  styles: {
    outer: { position: "fixed", top: 0, left: 0, width: "100%", height: "100%" },
    inner: { display: "table-cell" },
  },
  hide: function() {
    if (!this.state.open) return;
    this.restore();
    this.setState({open: false});
  },
  handleKeyDown: function(event) {
    if (event.which === this.KEY_ESC) this.hide();
  },
  handleVideoClick: function(event) {
    event.stopPropagation();
  },
  render: function() {
    return this.state.open ? (
      <div style={this.styles.outer} onClick={this.hide}>
        <div style={this.styles.inner}>
          <video onClick={this.handleVideoClick} src={this.props.url} controls />
        </div>
      </div>
    ) : null;
  },
});`

func TestLayerStyledByAnObjectAndClosedByTheNumberOfEscape(t *testing.T) {
	variants(t, styledLayer, map[string]string{
		"this.KEY_ESC) this.hide()":       "this.KEY_ESC) this.pause()",
		"event.which === this.KEY_ESC":    "event.which === this.KEY_ENTER",
		`position: "fixed"`:               `position: "relative"`,
		`height: "100%" }`:                `height: 40 }`,
		"    event.stopPropagation();":    "    this.play();",
		"style={this.styles.outer}":       "style={this.styles.inner}",
		"onClick={this.handleVideoClick}": "",
	}, jsxPage)
	variants(t, `function Panel({ open, onClose }) {
  useEffect(() => {
    const onKey = (event) => { if (event.keyCode === 27) { onClose(); } else if (event.keyCode === 13) { save(); } };
    window.addEventListener('keydown', onKey);
  }, []);
  return open && <div className="fixed inset-0" onClick={onClose}><div onClick={(event) => event.stopPropagation()}><Form /></div></div>;
}`, map[string]string{
		"=== 27) { onClose(); }": "=== 27) { blur(); }",
		"=== 27)":                "=== 37)",
		"{ onClose(); } else if (event.keyCode === 13) { save(); }": "{ blur(); } else if (event.keyCode === 13) { onClose(); }",
	}, jsxPage)
}
