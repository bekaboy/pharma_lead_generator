package middlewares

import (
	"context"
	"fmt"
	"strings"

	"firebase.google.com/go/auth"
	"github.com/NdoleStudio/httpsms/pkg/entities"
	"github.com/NdoleStudio/httpsms/pkg/telemetry"
	"github.com/gofiber/fiber/v3"
	"github.com/palantir/stacktrace"
)

// BearerAuth authenticates a user based on the bearer token
func BearerAuth(logger telemetry.Logger, tracer telemetry.Tracer, authClient *auth.Client) fiber.Handler {
	logger = logger.WithService("middlewares.BearerAuth")
	return func(c fiber.Ctx) error {
		_, span := tracer.StartFromFiberCtx(c, "middlewares.BearerAuth")
		defer span.End()

		authToken := c.Get(authHeaderBearer)
		if !strings.HasPrefix(authToken, bearerScheme) {
			span.AddEvent(fmt.Sprintf("The request header has no [%s] token", bearerScheme))
			return c.Next()
		}

		if len(authToken) > len(bearerScheme)+1 {
			authToken = authToken[len(bearerScheme)+1:]
		}

		ctxLogger := tracer.CtxLogger(logger, span)

		if authClient == nil {
			ctxLogger.Warn(fmt.Errorf("firebase auth disabled; ignoring bearer token"))
			return c.Next()
		}

		token, err := authClient.VerifyIDToken(context.Background(), authToken)
		if err != nil {
			msg := "invalid firebase id token"
			ctxLogger.Warn(tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg)))
			return c.Next()
		}

		span.AddEvent(fmt.Sprintf("[%s] token is valid", bearerScheme))

		authUser, ok := authContextFromToken(token)
		if !ok {
			ctxLogger.Warn(fmt.Errorf("firebase id token has no user identifier"))
			return c.Next()
		}

		c.Locals(ContextKeyAuthUserID, authUser)
		return c.Next()
	}
}

func authContextFromToken(token *auth.Token) (entities.AuthContext, bool) {
	userID, _ := token.Claims["user_id"].(string)
	if userID == "" {
		userID, _ = token.Claims["sub"].(string)
	}
	if userID == "" {
		return entities.AuthContext{}, false
	}

	email, _ := token.Claims["email"].(string)

	return entities.AuthContext{
		ID:    entities.UserID(userID),
		Email: email,
	}, true
}
