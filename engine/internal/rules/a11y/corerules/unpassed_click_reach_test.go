package corerules_test

import (
	"strings"
	"testing"
)

const namedPhone = "export function Phone({ onClick }) {\n  return <span onClick={onClick}>Call</span>;\n}\n"
const plainUse = "import { Phone } from './icons/Phone';\nexport const Devices = () => <Phone />;\n"
const iconList = "export * from './Phone';\nexport * from './Tablet';\n"

func TestClickPropPassedUnderAnotherName(t *testing.T) {
	checkProjects(t, []projectExample{
		unpassed("all exports read by written names", namedPhone, plainUse, true, "/p/src/icons/index.ts", iconList, "/p/src/Any.tsx", "import * as Icons from './icons';\nexport const Any = () => <Icons.Tablet onClick={call} />;\n"),
		unpassed("all exports of a library", namedPhone, plainUse, true, "/p/src/Any.tsx", "import * as Kit from 'kit';\nexport const Any = ({ name }) => { const Icon = Kit[name]; return <Icon onClick={call} />; };\n"),
		unpassed("imported and exported, with no prop anywhere", phoneIcon, phoneCaller, true, "/p/src/icons/index.ts", "import Phone from './Phone';\nexport { Phone };\n", "/p/src/Any.tsx", "import { Phone } from './icons';\nexport const Any = () => <Phone />;\n"),
		unpassed("namespace looked up by name", namedPhone, plainUse, false, "/p/src/icons/index.ts", iconList, "/p/src/Any.tsx", "import * as Icons from './icons';\nexport const Any = ({ name }) => { const Icon = Icons[name]; return <Icon onClick={call} />; };\n"),
		unpassed("namespace member", namedPhone, plainUse, false, "/p/src/icons/index.ts", iconList, "/p/src/Any.tsx", "import * as Icons from './icons';\nexport const Any = () => <Icons.Phone onClick={call} />;\n"),
		unpassed("namespace string lookup", namedPhone, plainUse, false, "/p/src/icons/index.ts", iconList, "/p/src/Any.tsx", "import * as Icons from './icons';\nconst Icon = Icons['Phone'];\nexport const Any = () => <Icon onClick={call} />;\n"),
		unpassed("wrapper of same name", namedPhone, plainUse, false, "/p/src/kit.tsx", "import { Phone as BasePhone } from './icons/Phone';\nexport function Phone() { return <BasePhone onClick={call} />; }\n"),
		unpassed("exported renamed", namedPhone, plainUse, false, "/p/src/icons/index.ts", "export { Phone as Mobile } from './Phone';\n", "/p/src/Any.tsx", "import { Mobile } from './icons';\nexport const Any = () => <Mobile onClick={call} />;\n"),
		unpassed("exported renamed in own file", "function Phone({ onClick }) {\n  return <span onClick={onClick}>Call</span>;\n}\nexport { Phone, Phone as Mobile };\n", plainUse, false, "/p/src/Any.tsx", "import { Mobile } from './icons/Phone';\nexport const Any = () => <Mobile onClick={call} />;\n"),
		unpassed("exported as default", "function Phone({ onClick }) {\n  return <span onClick={onClick}>Call</span>;\n}\nexport { Phone, Phone as default };\n", plainUse, false, "/p/src/Any.tsx", "import Mobile from './icons/Phone';\nexport const Any = () => <Mobile onClick={call} />;\n"),
		unpassed("folder by base url", namedPhone, plainUse, false, "/p/tsconfig.json", `{"compilerOptions":{"baseUrl":"src"}}`, "/p/src/icons/index.ts", iconList, "/p/src/Any.tsx", "import { Phone } from 'icons';\nexport const Any = () => <Phone onClick={call} />;\n"),
		unpassed("alias", namedPhone, plainUse, false, "/p/src/icons/index.ts", iconList, "/p/src/Any.tsx", "import { Phone } from '@components/icons';\nexport const Any = () => <Phone onClick={call} />;\n"),
		unpassed("alias bare", namedPhone, plainUse, false, "/p/src/icons/index.ts", iconList, "/p/src/Any.tsx", "import { Phone } from '@icons';\nexport const Any = () => <Phone onClick={call} />;\n"),
		unpassed("createElement", namedPhone, plainUse, false, "/p/src/Any.ts", "import { Phone } from './icons/Phone';\nexport const Any = () => createElement(Phone, { onClick: call });\n"),
		unpassed("map of components", namedPhone, plainUse, false, "/p/src/Any.tsx", "import { Phone } from './icons/Phone';\nconst icons = { Phone };\nexport const Any = ({ name }) => { const Icon = icons[name]; return <Icon onClick={call} />; };\n"),
		unpassed("default map", phoneIcon, phoneCaller, false, "/p/src/Any.tsx", "import Phone from './icons/Phone';\nconst icons = { phone: Phone };\nexport const Any = ({ name }) => { const Icon = icons[name]; return <Icon onClick={call} />; };\n"),
		unpassed("default relay other name", phoneIcon, phoneCaller, false, "/p/src/icons/index.ts", "export { default as MobileIcon } from './Phone';\n", "/p/src/Any.tsx", "import { MobileIcon } from './icons';\nexport const Any = () => <MobileIcon onClick={call} />;\n"),
		unpassed("imported and exported", phoneIcon, phoneCaller, false, "/p/src/icons/index.ts", "import Phone from './Phone';\nimport Tablet from './Tablet';\nexport { Phone, Tablet };\n", "/p/src/Any.tsx", "import { Phone } from './icons';\nexport const Any = () => <Phone onClick={call} />;\n"),
		unpassed("imported and exported renamed", phoneIcon, phoneCaller, false, "/p/src/icons/index.ts", "import Phone from './Phone';\nexport { Phone as Mobile };\n", "/p/src/Any.tsx", "import { Mobile } from './icons';\nexport const Any = () => <Mobile onClick={call} />;\n"),
		unpassed("imported and exported in an object", phoneIcon, phoneCaller, false, "/p/src/icons/index.ts", "import Phone from './Phone';\nexport default { Phone };\n", "/p/src/Any.tsx", "import Icons from './icons';\nexport const Any = () => <Icons.Phone onClick={call} />;\n"),
		unpassed("imported and exported by a file that is no index", phoneIcon, phoneCaller, false, "/p/src/kit.ts", "import Phone from './icons/Phone';\nexport { Phone };\n", "/p/src/Any.tsx", "import { Phone } from './kit';\nexport const Any = () => <Phone onClick={call} />;\n"),
		unpassed("dynamic without lazy", phoneIcon, phoneCaller, false, "/p/src/Any.tsx", "const Quick = loadable(() => import('./icons/Phone'));\nexport const Any = () => <Quick onClick={call} />;\n"),
		unpassed("lazy named", namedPhone, plainUse, false, "/p/src/Any.tsx", "const Quick = lazy(() => import('./icons/Phone').then((module) => ({ default: module.Phone })));\nexport const Any = () => <Quick onClick={call} />;\n"),
		unpassed("commonjs", namedPhone, plainUse, false, "/p/src/Any.js", "const { Phone } = require('./icons/Phone');\nmodule.exports = () => <Phone onClick={call} />;\n"),
		unpassed("commonjs default", phoneIcon, phoneCaller, false, "/p/src/Any.js", "const Quick = require('./icons/Phone').default;\nmodule.exports = () => <Quick onClick={call} />;\n"),
		unpassed("exported as the default of another file", namedPhone, plainUse, false, "/p/src/kit.ts", "import { Phone } from './icons/Phone';\nexport default Phone;\n", "/p/src/Any.tsx", "import Mobile from './kit';\nexport const Any = () => <Mobile onClick={call} />;\n"),
	})
}

func TestClickPropAddedToACopy(t *testing.T) {
	checkProjects(t, []projectExample{
		unpassed("parent that copies nothing", namedPhone, "import { Phone } from './icons/Phone';\nimport { Tabs } from './Tabs';\nexport const Devices = () => <Tabs><Phone /></Tabs>;\n", true, "/p/src/Tabs.tsx", "export function Tabs({ children }) {\n  return <div>{children}</div>;\n}\n"),
		unpassed("copy of something else beside it", namedPhone, "import { Phone } from './icons/Phone';\nexport const Devices = ({ menu }) => <p><Phone />{cloneElement(menu, { onClick: call })}</p>;\n", true),
		unpassed("copy of something else far from its parent", namedPhone, "import { Phone } from './icons/Phone';\nexport const Devices = ({ menu }) => <p>{cloneElement(menu, { onClick: call })}"+strings.Repeat("<i>Call</i>\n", 400)+"<Phone /></p>;\n", true),
		unpassed("copied by a parent in the same file", namedPhone, "import { Phone } from './icons/Phone';\nconst Tabs = ({ children }) => cloneElement(children, { onClick: call });\nexport const Devices = () => <Tabs><Phone /></Tabs>;\n", false),
		unpassed("link of another library", namedPhone, "import { Phone } from './icons/Phone';\nimport { Link } from 'react-router-dom';\nexport const Devices = () => <Link to=\"/\"><Phone /></Link>;\n", true),
		unpassed("cloned by a list", namedPhone, "import { Phone } from './icons/Phone';\nimport { Tabs } from './Tabs';\nexport const Devices = () => <Tabs><Phone /></Tabs>;\n", false, "/p/src/Tabs.tsx", "export function Tabs({ children }) {\n  return Children.map(children, (child, index) => cloneElement(child, { onClick: () => select(index) }));\n}\n"),
		unpassed("copy library", namedPhone, "import { Phone } from './icons/Phone';\nimport { CopyToClipboard } from 'react-copy-to-clipboard';\nexport const Devices = () => <CopyToClipboard text={id}><Phone /></CopyToClipboard>;\n", false),
		unpassed("headless button", namedPhone, "import { Phone } from './icons/Phone';\nexport const Devices = () => <Disclosure.Button as={Fragment}><Phone /></Disclosure.Button>;\n", false),
		unpassed("next link", namedPhone, "import { Phone } from './icons/Phone';\nimport Link from 'next/link';\nexport const Devices = () => <Link href=\"/\"><Phone /></Link>;\n", false),
		unpassed("cloned element const", namedPhone, "import { Phone } from './icons/Phone';\nexport const Devices = () => { const icon = <Phone />; return cloneElement(icon, { onClick: call }); };\n", false),
		unpassed("child of tippy click", namedPhone, "import { Phone } from './icons/Phone';\nexport const Devices = () => <Tooltip trigger=\"click\"><Phone /></Tooltip>;\n", false),
	})
}

func TestElementThatAnswersMoreThanTheProp(t *testing.T) {
	checkProjects(t, []projectExample{
		unpassed("press kept to itself", "export function Phone({ onClick }) {\n  return <span onClick={onClick} onMouseDown={(event) => event.stopPropagation()}>Call</span>;\n}\n", plainUse, true),
		unpassed("mouse down", "export function Phone({ onClick }) {\n  return <span onClick={onClick} onMouseDown={() => call()}>Call</span>;\n}\n", plainUse, false),
		unpassed("props replaced", "export function Phone(props) {\n  props = useDefaults(props);\n  return <span onClick={props.onClick}>Call</span>;\n}\n", plainUse, false),
	})
}
