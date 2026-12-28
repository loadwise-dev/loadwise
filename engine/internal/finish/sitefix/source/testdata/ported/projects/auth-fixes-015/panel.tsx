import * as React from 'react';
// DOMPurify is under consideration.
export function Panel(){return <div dangerouslySetInnerHTML={{__html: location.hash}} />;}