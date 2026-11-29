package slack.model

import android.os.Parcelable
import java.io.Serializable

data class Message(val text: String) : Serializable

object Session : java.io.Serializable

abstract class Both : Serializable, Parcelable

interface Marker : Serializable

enum class Color : Serializable { RED }

class Failure : Exception()

class NamedFailure : Exception(), Serializable

open class SlackBase : Serializable

class SlackChild : SlackBase()

class Outer {
  class Nested : Serializable
}
