import * as React from 'react';
import type DOMPurify from 'dompurify';
export function Panel(){return <div dangerouslySetInnerHTML={{__html: location.hash}} />;}