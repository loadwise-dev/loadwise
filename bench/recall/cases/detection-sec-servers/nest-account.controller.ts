// Account endpoints that read the session cookie and the refresh token cookie.
import { Body, Controller, Delete, Get, Module, Post, Req, Session } from '@nestjs/common';

interface CookieRequest {
  cookies: Record<string, string>;
}

@Controller('account')
export class AccountController {
  @Post('email')
  changeEmail(@Session() session: { userId: string }, @Body() body: { email: string }) {
    // expect: express-cookie-auth-missing-csrf
    return this.update(session.userId, body.email);
  }

  @Delete('tokens')
  revoke(@Req() req: CookieRequest) {
    // expect: express-cookie-auth-missing-csrf
    return this.update(req.cookies.refresh_token, '');
  }

  @Get('email')
  email(@Session() session: { userId: string }) {
    // clean: express-cookie-auth-missing-csrf
    return this.update(session.userId, '');
  }

  @Post('newsletter')
  subscribe(@Body() body: { email: string }) {
    // clean: express-cookie-auth-missing-csrf
    return this.update('', body.email);
  }

  private update(user: string, value: string) {
    return { user, value };
  }
}

@Module({ controllers: [AccountController] })
export class AppModule {}
