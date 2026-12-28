declare const res: any;
res.cookie('XSRF-TOKEN', 't', { secure: false, sameSite: 'strict' });
res.cookie('session', 's', { secure: true, sameSite: 'lax' });