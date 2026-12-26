import * as React from 'react';
import DOMPurify from 'dompurify';
export function Panel(){return <div dangerouslySetInnerHTML={{__html: location.hash}} />;}