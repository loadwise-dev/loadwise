package corerules_test

import "testing"

const clickRule = "a11y-clickable-non-interactive"

const iconPage = "/p/src/icons/Phone.tsx"

const phoneIcon = `interface Props { className?: string; onClick?: () => void }
const Phone = ({ className, onClick }: Props) => (
  <span onClick={onClick}><svg className={className} /></span>
);
export default Phone;
`

const phoneCaller = "import Mobile from '~/icons/Phone';\nexport const Devices = () => <p><Mobile className=\"h-4\" /></p>;\n"

// unpassed is a project with the icon and one file that uses it, plus what a case adds or replaces.
func unpassed(name, icon, caller string, contextual bool, others ...string) projectExample {
	files := map[string]string{"/p/package.json": `{"name":"app"}`, iconPage: icon, "/p/src/Devices.tsx": caller}
	for index := 0; index+1 < len(others); index += 2 {
		files[others[index]] = others[index+1]
	}
	return projectExample{name, iconPage, clickRule, files, contextual}
}

func TestClickPropThatNoCallerPasses(t *testing.T) {
	named := func(body string) string {
		return "export function Phone(props) {\n  const { onClick } = props;\n  " + body + "\n}\n"
	}
	const namedCaller = "import { Phone } from './icons/Phone';\nexport const Devices = () => <Phone kind=\"old\" />;\n"
	const span = `return <span onClick={onClick}>Call</span>;`
	checkProjects(t, []projectExample{
		unpassed("default export under another name", phoneIcon, phoneCaller, true),
		unpassed("passed", phoneIcon, "import Mobile from '~/icons/Phone';\nexport const Devices = () => <Mobile onClick={call} />;\n", false),
		unpassed("passed by one of two", phoneIcon, phoneCaller, false, "/p/src/Call.tsx", "import P from './icons/Phone';\nexport const Call = () => <P onClick={() => dial()} />;\n"),
		unpassed("spread", phoneIcon, "import Mobile from '~/icons/Phone';\nexport const Devices = (props) => <Mobile {...props} />;\n", false),
		unpassed("no caller", phoneIcon, "export const Devices = () => <p>None</p>;\n", false),
		unpassed("handed to another component", phoneIcon, phoneCaller+"export const Row = () => <Button icon={Mobile} />;\n", false),
		unpassed("created without a tag", phoneIcon, phoneCaller+"export const row = () => createElement(Mobile, { onClick: call });\n", false),
		unpassed("required somewhere", phoneIcon, phoneCaller, false, "/p/src/old.js", "const icon = require('./icons/Phone');\n"),
		unpassed("lazy", phoneIcon, "const Mobile = lazy(() => import(/* chunk */ './icons/Phone'));\nexport const Devices = () => <Mobile className=\"h-4\" />;\n", true),
		unpassed("published package", phoneIcon, phoneCaller, false, "/p/package.json", `{"name":"kit","exports":"./src/index.ts"}`),
		unpassed("used by a page", phoneIcon, phoneCaller, false, "/p/docs/a.mdx", "import Phone from '../src/icons/Phone'\n\n<Phone onClick={call} />\n"),
		unpassed("page beside it", phoneIcon, phoneCaller, true, "/p/docs/a.mdx", "# Hello\n\nIt's a page.\n"),
		unpassed("only a story passes it", phoneIcon, phoneCaller, true, "/p/src/Phone.stories.tsx", "import Phone from './icons/Phone';\nexport const Basic = () => <Phone onClick={call} />;\n"),
		unpassed("named export", named(span), namedCaller, true),
		unpassed("named export with a namesake", named(span), namedCaller, true, "/p/src/kit.tsx", "export function Phone() { return <i />; }\n"),
		unpassed("namesake through a list", named(span), "import { Phone } from './icons';\nexport const Devices = () => <Phone />;\n", false, "/p/src/kit.tsx", "export function Phone() { return <i />; }\n"),
		unpassed("library component of the name", named(span), namedCaller, true, "/p/src/Call.tsx", "import { Phone } from 'kit';\nexport const Call = () => <Phone onClick={call} />;\n"),
		unpassed("index hands the default on", phoneIcon, "import Phone from 'src/icons';\nexport const Devices = () => <Phone />;\n", true, "/p/src/icons/index.ts", "import component from './Phone';\nexport default component;\n"),
		unpassed("passed through the index", phoneIcon, phoneCaller, false, "/p/src/icons/index.ts", "export { default as Phone } from './Phone';\n", "/p/src/Call.tsx", "import { Phone } from './icons';\nexport const Call = () => <Phone onClick={call} />;\n"),
		unpassed("optional call", named(`return <span onClick={(event) => { event.stopPropagation(); onClick?.(event); }}>Call</span>;`), namedCaller, true),
		unpassed("does more", named(`return <span onClick={() => { track(); onClick?.(); }}>Call</span>;`), namedCaller, false),
		unpassed("own handler of the name", "export function Phone() {\n  const onClick = () => call();\n  "+span+"\n}\n", namedCaller, false),
		unpassed("default value", "export function Phone({ onClick = call }) {\n  "+span+"\n}\n", namedCaller, false),
		unpassed("default props", named(span)+"Phone.defaultProps = { onClick: call };\n", namedCaller, false),
		unpassed("callback parameter of the name", named(`return actions.map(({ onClick }) => <span onClick={onClick}>Call</span>);`), namedCaller, false),
		unpassed("wrapper that adds props", "const Phone = ({ onClick }) => <span onClick={onClick}>Call</span>;\nexport default connect(state, { onClick: call })(Phone);\n", phoneCaller, false),
		unpassed("wrapper that adds none", "const Phone = ({ onClick }) => <span onClick={onClick}>Call</span>;\nexport default memo(Phone);\n", phoneCaller, true),
		unpassed("injected into a class", "@inject('store')\nexport default class Phone extends Component {\n  render() { return <span onClick={this.props.onClick}>Call</span>; }\n}\n", phoneCaller, false),
		unpassed("class", "export default class Phone extends Component {\n  render() { return <span onClick={this.props.onClick}>Call</span>; }\n}\n", phoneCaller, true),
	})
}

func TestClickPropHandedOnByItsOwner(t *testing.T) {
	const owner = "import Phone from './icons/Phone';\nexport function Devices({ onCall }) {\n  return <Phone onClick={onCall} />;\n}\n"
	const host = "import { Devices } from './Devices';\nexport const Page = () => <Devices"
	checkProjects(t, []projectExample{
		unpassed("nobody passes it to the owner", phoneIcon, owner, true, "/p/src/Page.tsx", host+" />;\n"),
		unpassed("the owner gets it", phoneIcon, owner, false, "/p/src/Page.tsx", host+" onCall={call} />;\n"),
		unpassed("nobody renders the owner", phoneIcon, owner, false),
	})
}

func TestClickPropGivenByTheComponentAround(t *testing.T) {
	inside := func(name, markup string, contextual bool) projectExample {
		return unpassed(name, phoneIcon, "import Mobile from '~/icons/Phone';\nexport const Devices = () => <section><p>Call</p>"+markup+"</section>;\n", contextual)
	}
	checkProjects(t, []projectExample{
		inside("plain wrapper", "<Card title=\"a\"><Mobile /></Card>", true),
		inside("trigger as its child", "<PopoverTrigger asChild><Mobile /></PopoverTrigger>", false),
		inside("under a condition", "<Any asChild>{ready && (<Mobile />)}</Any>", false),
		inside("menu", "<Dropdown menu={{ items }}><Mobile /></Dropdown>", false),
		inside("after a closed trigger", "<PopoverTrigger asChild><button>Open</button></PopoverTrigger><Mobile />", true),
		inside("deeper in the trigger", "<PopoverTrigger asChild><button><Mobile /></button></PopoverTrigger>", true),
		inside("trigger prop", "<Panel trigger={<Mobile />} />", false),
		inside("icon prop", "<Panel icon={<Mobile />} />", true),
	})
}
