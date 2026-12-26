import * as React from 'react';
import DOMPurify from 'other-package';
export function Panel(){return <div dangerouslySetInnerHTML={{__html: location.hash}} />;}