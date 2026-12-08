// Renders the profile views; the template-raw-html-binding cases live in the templates under views/.
import ejs from 'ejs';
import { Eta } from 'eta';
import Handlebars from 'handlebars';
import Mustache from 'mustache';
import nunjucks from 'nunjucks';
import pug from 'pug';

const eta = new Eta({ views: 'views' });
nunjucks.configure('views', { autoescape: true });

export async function renderProfiles(user, templates) {
  return [
    await ejs.renderFile('views/profile.ejs', { user }),
    eta.render('profile', { user }),
    Handlebars.compile(templates.handlebars)({ user }),
    Mustache.render(templates.mustache, user),
    nunjucks.render('profile.njk', { user }),
    pug.renderFile('views/profile.pug', { user }),
  ];
}
