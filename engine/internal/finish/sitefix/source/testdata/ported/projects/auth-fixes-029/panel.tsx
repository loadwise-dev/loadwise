import * as React from 'react';
import DOMPurify from 'dompurify';
export function Panel(DOMPurify: unknown){return <div dangerouslySetInnerHTML={{__html: location.hash}} />;}