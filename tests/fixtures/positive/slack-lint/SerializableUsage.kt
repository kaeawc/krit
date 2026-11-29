package fixtures.positive.slacklint

import java.io.Externalizable
import java.io.ObjectInput
import java.io.ObjectOutput
import java.io.Serializable
import java.io.Serializable as JavaSerializable

data class User(val name: String) : Serializable

object Session : Serializable

class Qualified : java.io.Serializable

class Aliased : JavaSerializable

class Outer {
    class Nested(val id: Int) : Serializable
}

// An exception that names Serializable itself is reported; one Serializable only through Throwable is not.
class Failure(message: String) : Exception(message), Serializable

class Ordered(val rank: Int) : Comparable<Ordered>, Serializable {
    override fun compareTo(other: Ordered): Int = rank.compareTo(other.rank)
}

open class Base

// A source supertype with no Parcelable ancestor.
class Derived : Base(), Serializable

class External : Externalizable {
    override fun writeExternal(out: ObjectOutput) = Unit

    override fun readExternal(input: ObjectInput) = Unit
}

// Interfaces that name Serializable themselves, as in Lint.
interface Marker : Serializable

sealed interface Event : Serializable

class Host {
    companion object : Serializable

    class Holder {
        private companion object Named : Serializable
    }
}
